package upgrader

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

type storageImage struct {
	Ref    string
	ID     string
	Size   int64
	Remove bool
}

func (a *Agent) storageRepo() string {
	switch a.Deployment.Mode {
	case "quick":
		return "visionnexus"
	case "standalone", "production":
		return "visionnexus-v1-service"
	}
	return ""
}

func storageImageID(id string) bool {
	digest, ok := strings.CutPrefix(id, "sha256:")
	return ok && digestPattern.MatchString(digest)
}

// 只读镜像引用，不读取容器环境。停止的容器和其他 Compose 项目同样受保护。
func (a *Agent) containerImageRefs(ctx context.Context) (map[string]bool, error) {
	data, err := a.docker(ctx, "ps", "-aq", "--no-trunc")
	ids := strings.Fields(string(data))
	if err != nil || len(ids) == 0 {
		return nil, errors.New("无法核实容器镜像引用")
	}
	refs := make(map[string]bool)
	for batch := range slices.Chunk(ids, 100) {
		for _, id := range batch {
			if !digestPattern.MatchString(id) {
				return nil, errors.New("容器编号无效")
			}
		}
		args := []string{"inspect", "--type", "container", "--format", "{{.Image}}|{{.Config.Image}}"}
		out, err := a.docker(ctx, append(args, batch...)...)
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if err != nil || len(lines) != len(batch) {
			return nil, errors.New("无法核实所有容器的镜像引用")
		}
		for _, line := range lines {
			id, tag, ok := strings.Cut(line, "|")
			if !ok || !storageImageID(id) || tag == "" {
				return nil, errors.New("容器镜像引用无效")
			}
			refs[id], refs[strings.TrimPrefix(tag, "docker.io/library/")] = true, true
		}
	}
	return refs, nil
}

// 按历史任务中的确切标签核对不可变 ID。其他标签、仓库或不同摘要都视为共享引用。
func (a *Agent) inspectStorageImage(ctx context.Context, ref, id string) (storageImage, error) {
	repo := a.storageRepo()
	version, ok := strings.CutPrefix(ref, repo+":")
	if !a.Deployment.Verified || repo == "" || !ok || !versionPattern.MatchString(version) || !storageImageID(id) {
		return storageImage{}, errors.New("无法确认历史应用镜像归属")
	}
	const format = `{{.Id}}|{{.Architecture}}|{{.Os}}|{{.Size}}|{{json .RepoTags}}|{{json .RepoDigests}}`
	data, err := a.docker(ctx, "image", "inspect", ref, "--format", format)
	if err != nil {
		// inspect 失败本身不能证明镜像已不存在。
		listed, e := a.docker(ctx, "image", "ls", "--quiet", "--no-trunc", ref)
		if e == nil && len(listed) == 0 {
			return storageImage{}, nil
		}
		return storageImage{}, errors.New("无法核实历史应用镜像")
	}
	parts := strings.Split(strings.TrimSpace(string(data)), "|")
	if len(parts) != 6 {
		return storageImage{}, errors.New("镜像元数据不完整")
	}
	if parts[0] != id || parts[1] != a.Deployment.Architecture || parts[2] != "linux" {
		return storageImage{Ref: ref}, nil // 标签已被其他镜像占用，区别于已清理
	}
	var tags, digests []string
	size, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || size <= 0 || json.Unmarshal([]byte(parts[4]), &tags) != nil || json.Unmarshal([]byte(parts[5]), &digests) != nil {
		return storageImage{}, errors.New("镜像占用或引用无法确认")
	}
	unique := len(tags) == 1 && strings.TrimPrefix(tags[0], "docker.io/library/") == ref
	for _, digest := range digests {
		unique = unique && strings.TrimPrefix(digest, "docker.io/library/") == repo+"@"+id
	}
	return storageImage{Ref: ref, ID: id, Size: size, Remove: unique}, nil
}

// 调用方在发布锁内核实现场。按成功升级前实际运行的镜像倒序计数，当前应用不占名额。
func (a *Agent) storageImages(ctx context.Context, tasks []Task, current Site, keep int, protected map[string]bool) ([]storageImage, error) {
	repo := a.storageRepo()
	if repo == "" {
		return nil, nil
	}
	if keep < 0 || keep > 100 || !a.Deployment.Verified || !storageImageID(current.Image) || current.Reference == "" {
		return nil, errors.New("无法核实当前应用镜像或保留数量")
	}
	hash := a.deploymentHash()
	reserved := map[string]bool{current.Image: true, current.Reference: true}
	var candidates []Task
	for _, task := range tasks {
		if task.DeploymentHash != hash || task.Phase != "succeeded" {
			reserved[task.PreviousImage], reserved[task.TargetImage] = true, true
			reserved[task.Before.Image], reserved[task.Before.Reference] = true, true
			continue
		}
		if task.StartedAt.IsZero() || !versionPattern.MatchString(task.PreviousVersion) ||
			task.Before.Reference != repo+":"+task.PreviousVersion || task.Before.Image != task.PreviousImage ||
			!storageImageID(task.PreviousImage) || task.PreviousImage == current.Image || task.Before.Reference == current.Reference {
			continue
		}
		candidates = append(candidates, task)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	slices.SortFunc(candidates, func(x, y Task) int {
		if order := y.StartedAt.Compare(x.StartedAt); order != 0 {
			return order
		}
		return strings.Compare(x.ID, y.ID)
	})
	refs, err := a.containerImageRefs(ctx)
	if err != nil || !refs[current.Image] {
		return nil, errors.New("当前应用镜像与容器状态不一致")
	}
	// 历史记录可能远多于仍在本机的镜像，避免逐个探测早已清理的标签。
	listed, err := a.docker(ctx, "image", "ls", "--quiet", "--no-trunc", repo)
	if err != nil {
		return nil, errors.New("无法读取本机应用镜像清单")
	}
	local := make(map[string]bool)
	for _, id := range strings.Fields(string(listed)) {
		if !storageImageID(id) {
			return nil, errors.New("本机镜像清单缺少完整标识")
		}
		local[id] = true
	}
	var images []storageImage
	for _, task := range candidates {
		id, ref := task.PreviousImage, task.Before.Reference
		if !local[id] {
			continue
		}
		image, err := a.inspectStorageImage(ctx, ref, id)
		if err != nil {
			return nil, err
		}
		if image.ID == "" {
			continue
		}
		delete(local, id)
		image.Remove = image.Remove && keep > 0 && len(images) >= keep &&
			!reserved[id] && !reserved[ref] && !refs[id] && !refs[ref] && !protected[id] && !protected[ref]
		images = append(images, image)
	}
	return images, nil
}

func (a *Agent) removeStorageImage(ctx context.Context, image storageImage) error {
	if !image.Remove {
		return errors.New("该镜像受保留策略保护")
	}
	refs, err := a.containerImageRefs(ctx)
	if err != nil || refs[image.ID] || refs[image.Ref] {
		return errors.New("镜像已被引用或容器状态无法确认")
	}
	actual, err := a.inspectStorageImage(ctx, image.Ref, image.ID)
	if err != nil || actual.Ref == "" {
		return err
	}
	if actual != image {
		return errors.New("镜像引用或占用已变化，请重新预览")
	}
	// 使用完整 ID，拒绝强制删除，不连带移除父镜像。
	if _, err := a.docker(ctx, "image", "rm", "--no-prune", image.ID); err != nil {
		return errors.New("历史应用镜像清理失败，可能仍被占用")
	}
	return nil
}
