package sightcore

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestServiceIdentityOwner(t *testing.T) {
	scopes := []string{"sources:read", "sources:write", "models:read", "events:read"}
	id := serviceIdentity{CredentialID: uuid.NewString(), Scopes: scopes}
	if owner, err := id.owner(); err != nil || owner != singlePlatform {
		t.Fatalf("单平台服务身份未识别 %v", err)
	}
	legacy := uuid.NewString()
	if owner, err := (serviceIdentity{IntegrationID: json.RawMessage(`"` + legacy + `"`)}).owner(); err != nil || owner != legacy {
		t.Fatalf("旧接入方身份未保留 %v", err)
	}
	for name, change := range map[string]func(*serviceIdentity){
		"explicit null":      func(v *serviceIdentity) { v.IntegrationID = json.RawMessage(`null`) },
		"explicit empty":     func(v *serviceIdentity) { v.IntegrationID = json.RawMessage(`""`) },
		"restricted":         func(v *serviceIdentity) { v.SourceIDs = []string{} },
		"invalid credential": func(v *serviceIdentity) { v.CredentialID = uuid.Nil.String() },
		"missing scope":      func(v *serviceIdentity) { v.Scopes = scopes[:3] },
		"worker":             func(v *serviceIdentity) { v.Scopes = append(scopes, "worker:internal") },
		"admin":              func(v *serviceIdentity) { v.Scopes = append(scopes, "platform:admin") },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := id
			change(&candidate)
			if _, err := candidate.owner(); err == nil {
				t.Fatal("无效服务身份被接受")
			}
		})
	}
}
