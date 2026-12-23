package upgrader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStorageImages(t *testing.T) {
	for _, mode := range []string{"quick", "standalone", "production"} {
		t.Run(mode, func(t *testing.T) {
			a := &Agent{Deployment: Deployment{Mode: mode, Architecture: "arm64", Verified: true}}
			repo := a.storageRepo()
			if (mode == "quick" && repo != "visionnexus") || (mode != "quick" && repo != "visionnexus-v1-service") {
				t.Fatal(repo)
			}
			id := func(n int) string { return fmt.Sprintf("sha256:%064x", n) }
			ref := func(n int) string { return fmt.Sprintf("%s:v1.0.%d", repo, n) }
			current := Site{Reference: ref(12), Image: id(12)}
			var tasks []Task
			for i := 1; i <= 12; i++ {
				task := Task{ID: fmt.Sprintf("%032x", i), PreviousImage: id(i), PreviousVersion: fmt.Sprintf("v1.0.%d", i), Phase: "succeeded", StartedAt: time.Unix(int64(i), 0)}
				task.Before = Site{Image: id(i), Reference: ref(i)}
				task.DeploymentHash = a.deploymentHash()
				tasks = append(tasks, task)
			}
			tasks[0].DeploymentHash = "other"
			tasks[1].Before.Reference = "postgres:v1.0.2"
			tasks = append(tasks, tasks[8], Task{Phase: "rolled_back", TargetImage: id(3)})
			protected := map[string]bool{id(4): true, ref(5): true}
			busy, alias, missing, broken, drift := false, false, false, false, false
			var removed []string
			a.runner = func(_ context.Context, _ io.Reader, _ io.Writer, args ...string) ([]byte, error) {
				switch strings.Join(args[:3], " ") {
				case "docker ps -aq":
					return []byte(strings.Repeat("a", 64) + "\n" + strings.Repeat("b", 64)), nil
				case "docker inspect --type":
					if broken {
						return nil, errors.New("inspect failed")
					}
					n := 6
					if busy {
						n = 9
					}
					return fmt.Appendf(nil, "%s|%s\n%s|%s\n", current.Image, current.Reference, id(n), ref(n)), nil
				case "docker image inspect":
					for n := 3; n <= 11; n++ {
						if ref(n) != args[3] {
							continue
						}
						if missing && n == 9 {
							return nil, errors.New("not found")
						}
						tags := fmt.Sprintf(`[%q]`, ref(n))
						digests := fmt.Sprintf(`[%q]`, repo+"@"+id(n))
						if n == 7 || n == 9 && alias {
							tags = `["shared:latest","` + ref(n) + `"]`
						}
						if n == 8 {
							digests = `["different@` + id(n) + `"]`
						}
						if n == 9 && drift {
							n = 15
						}
						return fmt.Appendf(nil, "%s|arm64|linux|555|%s|%s", id(n), tags, digests), nil
					}
				case "docker image ls":
					if args[len(args)-1] == repo {
						var ids []string
						for n := 3; n <= 12; n++ {
							ids = append(ids, id(n))
						}
						return []byte(strings.Join(ids, "\n")), nil
					}
					if missing && args[len(args)-1] == ref(9) {
						return nil, nil
					}
				case "docker image rm":
					if !slices.Equal(args[3:], []string{"--no-prune", id(9)}) {
						t.Fatalf("非预期删除: %v", args)
					}
					removed = append(removed, args[4])
					missing = true
					return nil, nil
				}
				t.Fatalf("非预期 Docker 调用: %v", args)
				return nil, nil
			}
			for _, keep := range []int{0, 2} {
				images, err := a.storageImages(t.Context(), tasks, current, keep, protected)
				if err != nil || len(images) != 9 {
					t.Fatalf("镜像清单异常: %+v %v", images, err)
				}
				for i, image := range images {
					if image.ID != id(11-i) || image.Size != 555 || image.Remove != (keep == 2 && image.ID == id(9)) {
						t.Fatalf("镜像保留不符: %+v", image)
					}
				}
				if keep == 0 {
					continue
				}
				if err := a.removeStorageImage(t.Context(), images[0]); err == nil {
					t.Fatal("错误接受回滚版本")
				}
				item := images[2]
				for _, flag := range []*bool{&alias, &busy, &broken} {
					*flag = true
					if err := a.removeStorageImage(t.Context(), item); err == nil {
						t.Fatal("执行前引用变化未拦截")
					}
					*flag = false
				}
				drift = true
				if err := a.removeStorageImage(t.Context(), item); err == nil || len(removed) > 0 {
					t.Fatal("误删重绑标签")
				}
				drift = false
				for range 2 {
					if err := a.removeStorageImage(t.Context(), item); err != nil {
						t.Fatal(err)
					}
				}
				if len(removed) != 1 {
					t.Fatalf("删除次数不正确: %v", removed)
				}
			}
		})
	}
}
