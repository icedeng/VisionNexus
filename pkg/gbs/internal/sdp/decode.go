package sdp

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// 按 RFC 8866 的会话及媒体分区处理。不能把重复属性折叠到 map，
// 上层需要区分相同负载、冲突映射和多次声明的方向。
func Decode(body []byte) (*Message, error) {
	var fields []string
	for raw := range strings.SplitSeq(string(body), "\n") {
		row := strings.TrimSpace(raw)
		if row == "" {
			continue
		}
		_, value, ok := strings.Cut(row, "=")
		if !ok {
			return nil, fmt.Errorf(`failed to decode: DecodeError in line: delimiter "=" not found`)
		}
		if value == "" {
			return nil, fmt.Errorf("failed to decode: DecodeError in line: len(b) %d < (1 + 1), no value found after delimiter", len(row))
		}
		fields = append(fields, row)
	}
	var msg Message
	var current *Media
	stage := 0
	for index, row := range fields {
		_, value, _ := strings.Cut(row, "=")
		kind := row[0]
		section := "s"
		addr, attrs := &msg.Connection, &msg.Attributes
		if current != nil {
			section = "m"
			addr, attrs = &current.Connection, &current.Attributes
		}
		if position := strings.IndexByte("vos", kind); position >= 0 {
			if position < stage || current != nil {
				return nil, unexpected(section, stage, []string{"version", "origin", "session name"}[position])
			}
			stage = position + 1
		} else if current == nil && strings.ContainsRune("iuepcbtkaz", rune(kind)) {
			stage = 4
		}
		if current != nil && strings.ContainsRune("ueptrz", rune(kind)) {
			return nil, unexpected("m", 1, map[byte]string{'u': "URI", 't': "timing", 'r': "repeat", 'z': "tz-adjustments", 'e': "email", 'p': "phone"}[kind])
		}
		var err error
		switch kind {
		case 'v':
			if _, e := strconv.Atoi(value); e != nil {
				err = fmt.Errorf("failed to parse version: %w", e)
			}
		case 'o':
			msg.Origin, err = origin(value)
		case 's':
			msg.Name = value
		case 'u':
			msg.URI = value
		case 'm':
			var d MediaDescription
			d, err = description(value)
			msg.Medias = append(msg.Medias, Media{Description: d})
			current = &msg.Medias[len(msg.Medias)-1]
		case 'c':
			*addr, err = connection(value, section, index+1)
		case 'a':
			key, arg, colon := strings.Cut(value, ":")
			if colon && arg == "" {
				err = fmt.Errorf("failed to decode attribute: DecodeError in section %s: attribute without value", section)
			}
			*attrs = append(*attrs, Attribute{Key: key, Value: arg})
		case 't':
			if index > 0 && fields[index-1][0] == 't' {
				return nil, unexpected("t", 1, "timing")
			}
			period, e := timing(value)
			if e != nil {
				return nil, fmt.Errorf("failed to decode timing: decode failed: %w", e)
			}
			msg.Timing = append(msg.Timing, period)
		case 'b':
			_, limit, ok := strings.Cut(value, ":")
			if !ok {
				err = fmt.Errorf("failed to decode bandwidth: DecodeError in section %s: no value specified", section)
			} else if _, e := strconv.Atoi(limit); e != nil {
				err = fmt.Errorf("failed to convert decode bandwidth: %w", e)
			}
		case 'r', 'z':
			err = validateSchedule(kind, value)
			if kind == 'r' && err != nil {
				return nil, fmt.Errorf("failed to decode timing: decode failed: %w", err)
			}
			// y 和 f 的原始行、重复次数与版本约束由业务层单独验证。
		}
		if err != nil {
			if current != nil {
				return nil, fmt.Errorf("failed to decode media: failed to decode field: %w", err)
			}
			return nil, fmt.Errorf("failed to decode field: %w", err)
		}
	}
	if msg.Origin.Address == "" {
		return nil, fmt.Errorf("failed to decode message: DecodeError in section s: origin address not set")
	}
	if msg.Name == "" {
		return nil, fmt.Errorf("failed to decode message: DecodeError in section s: session name not set")
	}
	return &msg, nil
}
func unexpected(section string, index int, label string) error {
	prefix := map[string]string{"m": "failed to decode media: ", "t": "failed to decode timing: "}[section]
	return fmt.Errorf("%sdecode failed: field %s is unexpected: DecodeError in section %s: no matches in ordering array at %s[%d] for %s", prefix, label, section, section, index, label)
}
func origin(text string) (o Origin, err error) {
	parts := strings.Split(text, " ")
	if strings.Contains(text, "  ") {
		return o, fmt.Errorf("failed to decode origin: DecodeError in section s: unexpected second space in subfields")
	}
	if len(parts) != 6 {
		return o, fmt.Errorf("failed to decode origin: DecodeError in section s: unexpected subfields count %d != 6", len(parts))
	}
	o.Username, o.NetworkType, o.AddressType, o.Address = parts[0], parts[3], parts[4], parts[5]
	if o.SessionID, err = strconv.ParseInt(parts[1], 10, 64); err != nil {
		return o, fmt.Errorf("failed to decode sess-id: %w", err)
	}
	if o.SessionVersion, err = strconv.ParseInt(parts[2], 10, 64); err != nil {
		return o, fmt.Errorf("failed to decode sess-version: %w", err)
	}
	return o, nil
}
func description(text string) (d MediaDescription, err error) {
	const prefix = "failed to decode media description: DecodeError in section m: "
	items := strings.Split(text, " ")
	if strings.Contains(text, "  ") {
		return d, fmt.Errorf(prefix + "unexpected second space in subfields")
	}
	if len(items) < 3 {
		return d, fmt.Errorf(prefix+"unexpected subfields count %d < 3", len(items))
	}
	d.Type, d.Protocol, d.Formats = items[0], items[2], items[3:]
	ports := strings.Split(items[1], "/")
	if d.Port, err = strconv.Atoi(ports[0]); err != nil {
		return d, fmt.Errorf("failed to decode port: %w", err)
	}
	if len(ports) > 1 {
		if d.PortsNumber, err = strconv.Atoi(ports[1]); err != nil {
			return d, fmt.Errorf("failed to decode ports number: %w", err)
		}
	}
	return d, nil
}
func connection(text, section string, line int) (c ConnectionData, err error) {
	invalid := func(reason string) error {
		return fmt.Errorf("failed to decode connection data: DecodeError in %s/connection data at line %d: %s", section, line, reason)
	}
	parts := strings.Split(text, " ")
	if len(parts) < 3 {
		return c, invalid("connection-address is empty")
	}
	if len(parts) > 3 {
		return c, invalid("unexpected subfield count")
	}
	c.NetworkType, c.AddressType = parts[0], parts[1]
	address := strings.Split(parts[2], "/")
	if len(address) > 3 {
		return c, invalid("unexpected fourth element in address")
	}
	c.IP = net.ParseIP(address[0])
	if c.IP == nil {
		return c, fmt.Errorf("failed to decode connection data: invalid IP")
	}
	for i, n := range address[1:] {
		if _, e := strconv.ParseInt(n, 10, 64); e != nil {
			if i == 0 {
				return c, fmt.Errorf("bad connection data <%s> at <%s>: %w", n, parts[2], e)
			}
			return c, fmt.Errorf("failed to decode connection data: %w", e)
		}
	}
	return c, nil
}
func timing(text string) (period Timing, err error) {
	start, end, _ := strings.Cut(text, " ")
	if strings.Contains(end, " ") {
		return period, fmt.Errorf("failed to decode timing: DecodeError in section t: unexpected second space in timing")
	}
	for i, value := range []string{start, end} {
		n, e := strconv.ParseUint(value, 10, 64)
		if e != nil {
			return period, fmt.Errorf("failed to parse %s time: %w", []string{"start", "end"}[i], e)
		}
		if n != 0 {
			stamp := time.Unix(int64(n)-2208988800, 0)
			if i == 0 {
				period.Start = stamp
			} else {
				period.End = stamp
			}
		}
	}
	return period, nil
}
func validateSchedule(kind byte, text string) error {
	parts := strings.Fields(text)
	if kind == 'r' && len(parts) < 3 {
		return fmt.Errorf("failed to decode repeat: DecodeError in section t: unexpected subfields count %d < 3", len(parts))
	}
	if kind == 'z' && len(parts)%2 != 0 {
		return fmt.Errorf("failed to decode tz-adjustments: DecodeError in section s: unexpected subfields count %d", len(parts))
	}
	for _, field := range parts {
		if _, err := strconv.ParseInt(strings.TrimRight(field, "dhms"), 10, 64); err != nil {
			return err
		}
	}
	return nil
}
