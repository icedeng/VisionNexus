package config

import (
	"context"
	"testing"

	"github.com/ixugo/goddd/pkg/orm"
)

type configCapture struct{ ConfigStorer }

func (s configCapture) Config() ConfigStorer                  { return s }
func (s configCapture) Create(context.Context, *Config) error { return nil }
func (s configCapture) Update(_ context.Context, out *Config, change func(*Config), _ ...orm.QueryOption) error {
	out.ID = "42"
	out.Ext.SIP = &SIPConfig{Host: "before"}
	change(out)
	return nil
}

// 现有接口的 Data 与模型 Ext 名称不同，重写不得悄悄改变已有映射。
func TestConfigFieldMapping(t *testing.T) {
	core := NewCore(configCapture{})
	input := Ext{SIP: &SIPConfig{Host: "after"}}
	created, err := core.CreateConfig(t.Context(), &AddConfigInput{Type: "sip", Data: input})
	if err != nil || created.Type != "sip" || created.Ext.SIP != nil {
		t.Fatalf("新增映射不符 %+v %v", created, err)
	}
	saved, err := core.UpdateConfig(t.Context(), &EditConfigInput{Type: "sip", Data: input}, 42)
	if err != nil || saved.ID != "42" || saved.Type != "sip" || saved.Ext.SIP == nil || saved.Ext.SIP.Host != "before" {
		t.Fatalf("编辑映射不符 %+v %v", saved, err)
	}
}
