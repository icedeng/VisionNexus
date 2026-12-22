package upgrader

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

type Index struct {
	Product     string     `json:"product"`
	Channel     string     `json:"channel"`
	Sequence    int64      `json:"sequence"`
	PublishedAt time.Time  `json:"published_at"`
	ExpiresAt   time.Time  `json:"expires_at"`
	Releases    []Artifact `json:"releases"`
}
type Artifact struct {
	ID           string    `json:"id"`
	Path         string    `json:"path"`
	Purpose      string    `json:"purpose"`
	Version      string    `json:"version"`
	ArtifactType string    `json:"artifact_type"`
	OS           string    `json:"os"`
	Architecture string    `json:"architecture"`
	Size         int64     `json:"size" format:"int64"`
	SHA256       string    `json:"sha256"`
	FromVersions []string  `json:"from_versions"`
	SchemaTo     string    `json:"schema_to"`
	Grade        string    `json:"grade"`
	Notes        string    `json:"notes"`
	Impact       string    `json:"impact"`
	PublishedAt  time.Time `json:"published_at"`
}
type Update struct {
	Artifact
	BlockedReason string `json:"blocked_reason,omitempty"`
}

var assetPath = regexp.MustCompile(`^releases/[A-Za-z0-9._/-]+$`)

func VerifyIndex(raw, sig []byte, pub ed25519.PublicKey, channel string, now time.Time) (Index, error) {
	var idx Index
	if len(raw) > 2<<20 || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, raw, sig) {
		return idx, errors.New("更新索引签名无效")
	}
	if json.Unmarshal(raw, &idx) != nil || idx.Product != "visionnexus" || idx.Channel != channel ||
		channel != "stable" && channel != "beta" || idx.Sequence < 1 || idx.PublishedAt.IsZero() ||
		idx.PublishedAt.After(now.Add(5*time.Minute)) || !idx.ExpiresAt.After(now) ||
		!idx.ExpiresAt.After(idx.PublishedAt) || idx.Releases == nil {
		return idx, errors.New("索引产品、通道、序号或有效期无效")
	}
	seen := map[string]bool{}
	for _, a := range idx.Releases {
		if !assetPath.MatchString(a.Path) || path.Clean(a.Path) != a.Path ||
			!strings.HasPrefix(a.Path, "releases/"+a.Version+"/") || path.Base(a.Path) != a.ID ||
			len(a.ID) > 240 || seen[a.ID] || !versionPattern.MatchString(a.Version) || !semver.IsValid(a.Version) ||
			!digestPattern.MatchString(a.SHA256) || a.Size <= 0 || a.Size > MaxImage || a.PublishedAt.IsZero() ||
			!slices.Contains([]string{"quick", "service", "native"}, a.ArtifactType) ||
			!slices.Contains([]string{"manual", "agent"}, a.Purpose) ||
			!slices.Contains([]string{"amd64", "arm64"}, a.Architecture) ||
			!slices.Contains([]string{"linux", "windows", "darwin"}, a.OS) ||
			!slices.Contains([]string{"normal", "data", "major"}, a.Grade) ||
			a.Purpose == "agent" && a.Size > MaxUpload ||
			(a.Purpose == "agent") != strings.HasSuffix(a.ID, ".visionnexus-release.tar.gz") {
			return idx, errors.New("索引包含不合法的产物或路径")
		}
		seen[a.ID] = true
	}
	return idx, nil
}
func (idx Index) Match(t Target) []Update {
	out := []Update{}
	for _, a := range idx.Releases {
		if semver.IsValid(t.Version) && semver.Compare(a.Version, t.Version) <= 0 {
			continue
		}
		reason := ""
		switch {
		case !semver.IsValid(t.Version):
			reason = "当前版本待确认"
		case t.OS != a.OS || t.Architecture != a.Architecture:
			reason = "仅提供 " + a.OS + "/" + a.Architecture + " 产物"
		case t.Artifact() != a.ArtifactType:
			reason = "部署方式不匹配或待确认"
		case !slices.Contains(a.FromVersions, t.Version):
			reason = "不支持当前来源版本"
		case a.Purpose == "agent" && (a.Grade != "normal" || t.Schema == "" || t.Schema != a.SchemaTo || t.RequiredSchema != t.Schema):
			reason = "需人工维护数据库或服务"
		}
		out = append(out, Update{a, reason})
	}
	slices.SortStableFunc(out, func(a, b Update) int {
		if (a.BlockedReason == "") != (b.BlockedReason == "") {
			if a.BlockedReason == "" {
				return -1
			}
			return 1
		}
		return semver.Compare(b.Version, a.Version)
	})
	return out
}
