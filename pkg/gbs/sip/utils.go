package sip

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// Error 组合调用上下文与底层错误，保留原诊断文本。
type Error struct {
	err    error
	params []any
}

func NewError(cause error, details ...any) error { return &Error{err: cause, params: details} }
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	summary := fmt.Sprint(e.params...)
	if e.err == nil {
		return summary
	}
	return summary + " err:" + e.err.Error()
}

func JSONDecode(data []byte, out any) error { return json.Unmarshal(data, out) }
func JSONEncode(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		slog.Error("JSONEncode error:", "err", err)
	}
	return encoded
}

// 序列号包含上下界，使用无符号区间避免跨过零值时有符号溢出。
func RandInt(low, high int) int {
	if low > high {
		return 0
	}
	span := uint(high) - uint(low) + 1
	if span == 0 {
		return int(mathrand.Uint())
	}
	return low + int(mathrand.UintN(span))
}

// 对话和分支标识仅使用字母数字，拒绝不完整的最后一组，避免取余偏差。
func RandString(n int) string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const limit = 256 - 256%len(alphabet)
	result := make([]byte, n)
	for used := 0; used < n; {
		random := result[used:]
		if _, err := cryptorand.Read(random); err != nil {
			panic(err)
		}
		for _, value := range random {
			if int(value) >= limit {
				continue
			}
			result[used] = alphabet[int(value)%len(alphabet)]
			used++
		}
	}
	return string(result)
}

// 每次请求独占连接。拨号最多 20 秒，建立连接后读写合计最多 30 秒。
func callbackClient() *http.Client {
	dialer := net.Dialer{Timeout: 20 * time.Second}
	transport := &http.Transport{DisableKeepAlives: true, MaxIdleConnsPerHost: 200}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		_ = c.SetDeadline(time.Now().Add(30 * time.Second))
		return c, nil
	}
	return &http.Client{Transport: transport}
}

// 业务层自行判断非 2xx 的响应内容。
func readCallback(resp *http.Response, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return payload, nil
}

func GetRequest(url string) ([]byte, error) { return readCallback(callbackClient().Get(url)) }
func PostRequest(url, contentType string, body io.Reader) ([]byte, error) {
	return readCallback(callbackClient().Post(url, contentType, body))
}

// 两种 JSON 调用使用同一份请求格式，保留重定向时可重读的请求体。
func postJSON(endpoint string, value any) (*http.Response, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return callbackClient().Post(endpoint, "application/json;charset=UTF-8", bytes.NewReader(data))
}

func PostJSONRequest(url string, value any) ([]byte, error) {
	return readCallback(postJSON(url, value))
}

// PostJSONNotification 用于不消费回执内容的通知，仍同步读完响应并报告传输错误。
func PostJSONNotification(endpoint string, value any) error {
	resp, err := postJSON(endpoint, value)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

// XMLDecode 解码 xml
func XMLDecode(data []byte, v any) error {
	destination := reflect.ValueOf(v)
	if !destination.IsValid() || destination.Kind() != reflect.Pointer || destination.IsNil() {
		return fmt.Errorf("XML decode destination must be a non-nil pointer")
	}
	decode := func(input []byte) (reflect.Value, error) {
		temporary := reflect.New(destination.Elem().Type())
		if err := xmlDecode(input, temporary.Interface()); err != nil {
			return reflect.Value{}, err
		}
		return temporary.Elem(), nil
	}

	decoded, err := decode(data)
	if err == nil {
		destination.Elem().Set(decoded)
		return nil
	}
	value := string(data)
	value = strings.Replace(value, `<?xml version="1.0"?>`, `<?xml version="1.0" encoding="GB2312"?>`, 1)
	value = strings.Replace(value, `UTF-8`, `GB2312`, 1)
	decoded, err = decode([]byte(value))
	if err != nil {
		return err
	}
	destination.Elem().Set(decoded)
	return nil
}

func xmlDecode(data []byte, v any) error {
	decoder := NewGBXMLDecoder(data)
	return decoder.Decode(v)
}

// NewGBXMLDecoder 创建兼容国标信令字符集的 XML 解码器。
// 对实际 UTF-8 字节保留历史上的宽容处理；非 UTF-8 字节统一按 GB18030
// （兼容 GB2312/GBK）解码，并修复设备常见的缺失或错误 UTF-8 声明。
func NewGBXMLDecoder(data []byte) *xml.Decoder {
	sourceUTF8 := utf8.Valid(data)
	input := data
	if !sourceUTF8 {
		input = xmlDocumentWithEncoding(data, "GB18030")
	}
	decoder := xml.NewDecoder(bytes.NewReader(input))
	decoder.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		if sourceUTF8 {
			return input, nil
		}
		return simplifiedchinese.GB18030.NewDecoder().Reader(input), nil
	}
	return decoder
}

// XMLEncode XML编码器
func XMLEncode(data any) ([]byte, error) {
	b, err := xml.Marshal(data)
	if err != nil {
		slog.Error("MarshalIndent", "err", err)
		return nil, err
	}
	return EncodeGBXMLDocument(b)
}

// EncodeGBXMLDocument 把 UTF-8 XML 文档规范化为实际 GBK 字节，并声明 GB2312。
// GBK 覆盖 GB2312 字符集，保持项目既有的国标设备兼容策略。
func EncodeGBXMLDocument(data []byte) ([]byte, error) {
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("GB XML encoder requires UTF-8 input")
	}
	return Utf8ToGbk(xmlDocumentWithEncoding(data, "GB2312"))
}

func xmlDocumentWithEncoding(data []byte, charset string) []byte {
	const declarationPrefix = "<?xml"
	if !bytes.HasPrefix(data, []byte(declarationPrefix)) {
		prefix := []byte("<?xml version=\"1.0\" encoding=\"" + charset + "\"?>\n")
		return append(prefix, data...)
	}
	declarationEnd := bytes.Index(data, []byte("?>"))
	if declarationEnd < 0 {
		return data
	}
	declaration := data[:declarationEnd]
	lowerDeclaration := strings.ToLower(string(declaration))
	encodingIndex := strings.Index(lowerDeclaration, "encoding")
	if encodingIndex < 0 {
		result := make([]byte, 0, len(data)+len(charset)+12)
		result = append(result, data[:declarationEnd]...)
		result = append(result, []byte(" encoding=\"")...)
		result = append(result, charset...)
		result = append(result, '"')
		result = append(result, data[declarationEnd:]...)
		return result
	}
	valueStart := encodingIndex + len("encoding")
	for valueStart < len(declaration) && strings.ContainsRune(abnfWs, rune(declaration[valueStart])) {
		valueStart++
	}
	if valueStart >= len(declaration) || declaration[valueStart] != '=' {
		return data
	}
	valueStart++
	for valueStart < len(declaration) && strings.ContainsRune(abnfWs, rune(declaration[valueStart])) {
		valueStart++
	}
	if valueStart >= len(declaration) || declaration[valueStart] != '\'' && declaration[valueStart] != '"' {
		return data
	}
	quote := declaration[valueStart]
	valueStart++
	valueEnd := bytes.IndexByte(declaration[valueStart:], quote)
	if valueEnd < 0 {
		return data
	}
	valueEnd += valueStart
	result := make([]byte, 0, len(data)-valueEnd+valueStart+len(charset))
	result = append(result, data[:valueStart]...)
	result = append(result, charset...)
	result = append(result, data[valueEnd:]...)
	return result
}

func Max(a, b int64) int64           { return max(a, b) }
func ResolveSelfIP() (net.IP, error) { return resolveSelfIPForFamily(0) }

func resolveSelfIPForFamily(family int) (net.IP, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	addrs := make([]net.Addr, 0)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		ifaceAddrs, err := iface.Addrs()
		if err != nil {
			return nil, err
		}
		addrs = append(addrs, ifaceAddrs...)
	}
	return selectSelfIP(addrs, family)
}

func selectSelfIP(addrs []net.Addr, family int) (net.IP, error) {
	var ipv6 net.IP
	for _, addr := range addrs {
		var ip net.IP
		switch value := addr.(type) {
		case *net.IPNet:
			ip = value.IP
		case *net.IPAddr:
			ip = value.IP
		}
		if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
			continue
		}
		if ip4 := ip.To4(); ip4 != nil {
			if family == 0 || family == 4 {
				return ip4, nil
			}
			continue
		}
		if ip.To16() != nil && family != 4 && ipv6 == nil {
			ipv6 = ip
		}
	}
	if ipv6 != nil {
		return ipv6, nil
	}
	return nil, errors.New("server not connected to a usable network")
}

func GbkToUtf8(input []byte) ([]byte, error) { return simplifiedchinese.GBK.NewDecoder().Bytes(input) }
func Utf8ToGbk(input []byte) ([]byte, error) {
	encoded, err := simplifiedchinese.GBK.NewEncoder().Bytes(input)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}
