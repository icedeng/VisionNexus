// Package onvifwire 仅处理设备端和服务端共用的 SOAP 信封及认证字段。
package onvifwire

import (
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/beevik/etree"
)

const (
	Recording    = "http://www.onvif.org/ver10/recording/wsdl"
	Search       = "http://www.onvif.org/ver10/search/wsdl"
	Replay       = "http://www.onvif.org/ver10/replay/wsdl"
	Events       = "http://www.onvif.org/ver10/events/wsdl"
	Notification = "http://docs.oasis-open.org/wsn/b-2"
	PTZ          = "http://www.onvif.org/ver20/ptz/wsdl"
	Media        = "http://www.onvif.org/ver10/media/wsdl"
	Device       = "http://www.onvif.org/ver10/device/wsdl"
	Discovery    = "http://schemas.xmlsoap.org/ws/2005/04/discovery"
	Addressing   = "http://schemas.xmlsoap.org/ws/2004/08/addressing"
	ContentType  = "application/soap+xml; charset=utf-8"
	security     = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-"
)

type Envelope struct {
	Doc          *etree.Document
	Header, Body *etree.Element
}

func New() Envelope {
	doc := etree.NewDocument()
	root := doc.CreateElement("s:Envelope")
	for _, ns := range [][2]string{{"s", "http://www.w3.org/2003/05/soap-envelope"}, {"tr2", "http://www.onvif.org/ver20/media/wsdl"}, {"trc", Recording}, {"tse", Search}, {"trp", Replay}, {"tev", Events}, {"wsnt", Notification}, {"wsa", "http://www.w3.org/2005/08/addressing"}, {"tns1", "http://www.onvif.org/ver10/topics"}, {"tds", Device}, {"trt", Media}, {"tt", "http://www.onvif.org/ver10/schema"}, {"tptz", "http://www.onvif.org/ver20/ptz/wsdl"}, {"timg", "http://www.onvif.org/ver20/imaging/wsdl"}, {"wsse", security + "wssecurity-secext-1.0.xsd"}, {"wsu", security + "wssecurity-utility-1.0.xsd"}, {"a", Addressing}, {"d", Discovery}, {"dn", "http://www.onvif.org/ver10/network/wsdl"}} {
		root.CreateAttr("xmlns:"+ns[0], ns[1])
	}
	return Envelope{doc, root.CreateElement("s:Header"), root.CreateElement("s:Body")}
}
func Parse(raw []byte) (Envelope, error) {
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(raw); err != nil {
		return Envelope{}, err
	}
	root := doc.Root()
	if root == nil || root.Tag != "Envelope" {
		return Envelope{}, errors.New("invalid SOAP envelope")
	}
	return Envelope{doc, root.SelectElement("Header"), root.SelectElement("Body")}, nil
}
func (e Envelope) Operation() *etree.Element {
	if e.Body != nil {
		children := e.Body.ChildElements()
		if len(children) == 1 {
			return children[0]
		}
	}
	return nil
}
func Field(parent *etree.Element, key, value string) *etree.Element {
	child := parent.CreateElement(key)
	child.SetText(value)
	return child
}
func Text(parent *etree.Element, path string) string {
	if parent != nil {
		if el := parent.FindElement(path); el != nil {
			return el.Text()
		}
	}
	return ""
}

// DirectText 拼接同层字符数据，跳过注释、处理指令和子元素，保留原有空白。
func DirectText(field *etree.Element) string {
	if field == nil {
		return ""
	}
	if len(field.Child) <= 1 {
		return field.Text()
	}
	var value strings.Builder
	for _, child := range field.Child {
		if text, ok := child.(*etree.CharData); ok {
			value.WriteString(text.Data)
		}
	}
	return value.String()
}

// WS-Security UsernameToken 中的摘要必须使用 SHA-1。
func digest(nonce []byte, created, password string) string {
	h := sha1.New()
	h.Write(nonce)
	h.Write([]byte(created))
	h.Write([]byte(password))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}
func (e Envelope) Sign(user, password string) {
	if user == "" || password == "" {
		return
	}
	var nonce [24]byte
	rand.Read(nonce[:])
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	token := e.Header.CreateElement("wsse:Security").CreateElement("wsse:UsernameToken")
	Field(token, "wsse:Username", user)
	Field(token, "wsse:Password", digest(nonce[:], stamp, password)).CreateAttr("Type", security+"username-token-profile-1.0#PasswordDigest")
	Field(token, "wsse:Nonce", base64.StdEncoding.EncodeToString(nonce[:])).CreateAttr("EncodingType", security+"soap-message-security-1.0#Base64Binary")
	Field(token, "wsu:Created", stamp)
}
func (e Envelope) Authenticated(user, password string) bool {
	if e.Header == nil || user == "" || password == "" {
		return false
	}
	token := e.Header.FindElement("Security/UsernameToken")
	if token == nil || strings.TrimSpace(Text(token, "Username")) != user {
		return false
	}
	secret := token.SelectElement("Password")
	if secret == nil {
		return false
	}
	kind := secret.SelectAttrValue("Type", "")
	if idx := strings.LastIndexByte(kind, '#'); idx >= 0 {
		kind = kind[idx+1:]
	}
	want := password
	switch strings.ToLower(kind) {
	case "passwordtext":
	case "passworddigest", "":
		nonce := strings.TrimSpace(Text(token, "Nonce"))
		stamp := strings.TrimSpace(Text(token, "Created"))
		if nonce == "" || stamp == "" {
			return false
		}
		data, err := base64.StdEncoding.DecodeString(nonce)
		if err != nil {
			data = []byte(nonce)
		}
		want = digest(data, stamp, password)
	default:
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(strings.TrimSpace(secret.Text()))) == 1
}
