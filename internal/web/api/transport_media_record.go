package api

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/shirou/gopsutil/v4/disk"
)

// 部标预览固定输出 10 fps JPEG。录制由同一会话供帧，不重复向车载终端点播。
type transportRecorder struct {
	core    recording.Core
	cid     string
	seconds int
	segment *transportSegment
}
type transportSegment struct {
	root, path string
	start      time.Time
	count      int
	cmd        *exec.Cmd
	pipe       io.WriteCloser
	cancel     context.CancelFunc
}

func (r *transportRecorder) begin(ctx context.Context) error {
	if !r.core.IsEnabled() {
		return errors.New("平台录像已禁用")
	}
	storage, err := r.core.StorageFor(ctx, recording.LocalNode)
	if err != nil || storage.Mount == "" {
		return errors.New("请先配置默认节点的录像挂载目录")
	}
	usage, err := disk.UsageWithContext(ctx, storage.Mount)
	if err != nil || usage.Free < 256<<20 || usage.UsedPercent >= 95 {
		return errors.New("默认录像目录不可用或空间不足")
	}
	file, err := os.CreateTemp(storage.Mount, "jt-*.mp4")
	if err != nil {
		return errors.New("无法在默认节点录像目录创建文件")
	}
	_ = file.Close()
	// HTTP 取消后仍要排空编码器并提交最后一段。独立超时避免异常子进程滞留。
	worker, cancel := context.WithTimeout(context.Background(), time.Duration(r.seconds+30)*time.Second)
	cmd := exec.CommandContext(worker, "ffmpeg", "-nostdin", "-loglevel", "error", "-f", "image2pipe", "-framerate", "10", "-c:v", "mjpeg", "-i", "pipe:0", "-an", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2", "-threads", "2", "-preset", "veryfast", "-movflags", "+faststart", "-y", file.Name())
	pipe, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		if pipe != nil {
			pipe.Close()
		}
		os.Remove(file.Name())
		return errors.New("无法启动部标录制，请检查 FFmpeg 和 libx264")
	}
	r.segment = &transportSegment{root: storage.Root, path: file.Name(), start: time.Now(), cmd: cmd, pipe: pipe, cancel: cancel}
	return nil
}

func (r *transportRecorder) write(ctx context.Context, jpeg []byte) (int64, error) {
	if r.segment == nil {
		if err := r.begin(ctx); err != nil {
			return 0, err
		}
	}
	part := r.segment
	// 编码器异常阻塞时及时释放当前点播，不让慢盘占满全部媒体窗口。
	deadline := time.AfterFunc(8*time.Second, part.cancel)
	_, err := part.pipe.Write(jpeg)
	deadline.Stop()
	if err != nil {
		return 0, errors.New("部标录像写入失败，请检查录像目录和编码器")
	}
	part.count++
	if part.count >= r.seconds*10 || time.Since(part.start) >= time.Duration(r.seconds)*time.Second {
		return r.finish()
	}
	return 0, nil
}
func (r *transportRecorder) finish() (int64, error) {
	part := r.segment
	if part == nil {
		return 0, nil
	}
	r.segment = nil
	defer part.cancel()
	timeout := time.AfterFunc(10*time.Second, part.cancel)
	defer timeout.Stop()
	part.pipe.Close()
	err := part.cmd.Wait()
	info, statErr := os.Stat(part.path)
	if err != nil || statErr != nil || info.Size() == 0 || part.count == 0 {
		os.Remove(part.path)
		return 0, errors.New("部标录像封装失败，请检查 FFmpeg 和存储空间")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	meta, err := r.core.DescribeFile(ctx, recording.LocalNode, "", filepath.Join(part.root, filepath.Base(part.path)), info.Size())
	if err != nil {
		os.Remove(part.path)
		return 0, errors.New("录像目录映射或文件校验失败")
	}
	duration := time.Duration(part.count) * 100 * time.Millisecond
	meta.CID, meta.App, meta.Stream = r.cid, "jt1078", r.cid
	meta.StartedAt = orm.Time{Time: part.start}
	meta.EndedAt = orm.Time{Time: part.start.Add(duration)}
	meta.Duration = duration.Seconds()
	saved, err := r.core.CreateRecording(ctx, &meta)
	if err != nil {
		os.Remove(part.path)
		return 0, errors.New("部标录像索引保存失败")
	}
	return saved.ID, nil
}
