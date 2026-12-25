package upgrader

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
)

func TestComponentStorageProtectsOfflineAndPlanReferences(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{StateDir: base, PublicKey: pub, Deployment: Deployment{OS: "linux", Architecture: "amd64", Verified: true}}
	before := BinaryVersion
	BinaryVersion = "v2.0.0"
	t.Cleanup(func() { BinaryVersion = before })
	backup := filepath.Join(a.componentDir("upgrader"), "backups", newID(), "program")
	dir := filepath.Join(base, "component-cache")
	for _, path := range []string{filepath.Dir(backup), dir} {
		if err = os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(backup, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = atomicJSON(filepath.Join(a.componentDir("upgrader"), "registration.json"), componentRegistration{InstanceID: "upgrader", Component: "upgrader", HostID: "host"}); err != nil {
		t.Fatal(err)
	}
	store := func(version string, offline bool) cp.Artifact { return storeTestComponent(t, a, key, version, offline) }
	old := store("v1.0.0", false)
	offline := store("v1.1.0", true)
	store("v1.1.0", false)
	previous := store("v1.2.0", false)
	store("v1.3.0", false)
	store("v2.0.0", false)
	legacy := newID()
	pending := planRecord{Plan: ComponentPlan{Actor: "admin", ID: newID(), Steps: []ComponentStep{{Component: "upgrader", InstanceID: "upgrader", SHA256: old.SHA256, Phase: "queued"}, {Component: "platform", InstanceID: "platform", ArtifactID: legacy, Phase: "queued"}}}}
	completed := planRecord{Plan: ComponentPlan{Actor: "admin", ID: newID(), Steps: []ComponentStep{{Component: "upgrader", InstanceID: "upgrader", From: previous.Version, Phase: "succeeded"}}}}
	if err = a.saveRecord(&completed, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"scheduled", "ready", "partial", "failed", "cancelled"} {
		if err = a.saveRecord(&pending, phase, ""); err != nil {
			t.Fatal(err)
		}
		var p storagePlan
		p.Policy.PackageKeep = 1
		if err = a.planComponentStorage(&p, a.planRecords()); err != nil {
			t.Fatal(err)
		}
		if p.Report.Backups.Bytes != 3 || p.Report.Components[1].Programs.Count != 1 || p.Report.Packages.Count != 5 || p.Report.History.Count != 2 {
			t.Fatalf("意外的统计结果 %+v", p.Report)
		}
		if phase != "cancelled" {
			if !a.componentPlatformPackages()[legacy] || p.count() != 0 {
				t.Fatalf("%s 未保护有效引用", phase)
			}
			continue
		}
		if p.count() != 1 || p.ComponentFiles[0].Artifact.SHA256 != old.SHA256 {
			t.Fatal("历史缓存保留范围错误")
		}
		if err = a.removeComponentCache(p.ComponentFiles[0]); err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(a.packagePath(old.SHA256)); !os.IsNotExist(err) {
			t.Fatal("应清理的历史包未删除")
		}
		for _, file := range []string{backup, a.packagePath(offline.SHA256), a.packagePath(previous.SHA256)} {
			if _, err = os.Stat(file); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func storeTestComponent(t *testing.T, a *Agent, key ed25519.PrivateKey, version string, offline bool) cp.Artifact {
	dir := filepath.Join(a.StateDir, "component-cache")
	pub := a.PublicKey
	t.Helper()
	program := make([]byte, 64)
	copy(program, "\x7fELF\x02\x01\x01")
	program[16], program[18] = 2, 62
	copy(program[48:], version)
	manifest := cp.Manifest{Product: "visionnexus", Component: "upgrader", Version: version, Build: strings.Repeat("a", 40), Channel: "stable", OS: "linux", Architecture: "amd64", Deployments: []string{"systemd"}, FromVersions: []string{"v0.1.0"}, RequiredCapabilities: []string{"self_update_v1"}, Protocol: AgentVersion, StateFormat: "v1", MinExecutor: ExecutorVersion, Impact: "restart", KeyID: cp.KeyID(pub), BinarySHA256: Digest(program), BinarySize: int64(len(program))}
	data, e := json.Marshal(manifest)
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.CreateTemp(dir, ".incoming-")
	if e != nil {
		t.Fatal(e)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for i, body := range [][]byte{data, ed25519.Sign(key, data), program} {
		name := []string{"manifest.json", "manifest.sig", "program"}[i]
		if e = tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR, Size: int64(len(body))}); e != nil {
			t.Fatal(e)
		}
		if _, e = tw.Write(body); e != nil {
			t.Fatal(e)
		}
	}
	if tw.Close() != nil || gz.Close() != nil || f.Close() != nil {
		t.Fatal("归档失败")
	}
	art, e := cp.ReadOffline(f.Name(), pub)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.storeComponentPackage(f.Name(), art, offline); e != nil {
		t.Fatal(e)
	}
	return art
}
