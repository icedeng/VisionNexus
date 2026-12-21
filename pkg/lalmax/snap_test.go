package lalmax

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// 默认沿用本机测试流。显式配置联调目标后，接口错误必须让验收失败。
func TestLiveFrameEndpoints(t *testing.T) {
	base, hasURL := os.LookupEnv("VISIONNEXUS_TEST_LALMAX_URL")
	stream, hasStream := os.LookupEnv("VISIONNEXUS_TEST_LALMAX_STREAM")
	if !hasURL {
		base = "http://localhost:8080"
	}
	if !hasStream {
		stream = "live/test"
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#") {
		t.Fatal("请指定不含凭据、查询参数或片段的 Lalmax HTTP 服务地址")
	}
	if strings.TrimSpace(stream) == "" || strings.ContainsAny(stream, "&#?+% \t\n\r") {
		t.Fatal("请指定不含空白、转义或查询参数的测试流名")
	}
	engine := NewEngine().SetConfig(Config{URL: strings.TrimRight(base, "/")})
	for _, kind := range []SnapType{SnapTypeImage, SnapTypeKeyFrame} {
		t.Run(string(kind), func(t *testing.T) {
			read := engine.GetSnapshot
			if kind == SnapTypeKeyFrame {
				read = engine.GetKeyFrameData
			}
			frame, err := read(t.Context(), stream)
			if err != nil {
				if !hasURL && !hasStream {
					t.Skip("未取得本机测试流，实流验收请指定 VISIONNEXUS_TEST_LALMAX_URL")
				}
				// 远端错误可能包含完整地址、流名或响应正文。
				t.Fatal("取帧请求失败，请核对测试节点、接口和推流状态")
			}
			if len(frame) == 0 {
				t.Fatal("已连接的节点返回空帧")
			}
			if kind == SnapTypeImage {
				cfg, format, err := image.DecodeConfig(bytes.NewReader(frame))
				if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 32000000 {
					t.Fatal("快照格式或尺寸不符合平台抓拍要求")
				}
				if _, _, err := image.Decode(bytes.NewReader(frame)); err != nil {
					t.Fatal("快照无法解码为有效的 PNG 或 JPEG 图片")
				}
				t.Logf("%s %dx%d", format, cfg.Width, cfg.Height)
				return
			}
			checkLiveKeyFrame(t, frame)
		})
	}
}

// 使用项目已有的 ffprobe 解码测试流，检查首帧，避免将错误页或静态图片当成关键帧。
func checkLiveKeyFrame(t *testing.T, data []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "pipe",
		"-select_streams", "v:0", "-show_entries", "stream=codec_name:frame=key_frame,width,height", "-of", "json", "-i", "pipe:0")
	cmd.Stdin = bytes.NewReader(data)
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	out, err := cmd.Output()
	if err != nil || diagnostics.Len() != 0 {
		t.Fatal("关键帧解码失败，请检查 ffprobe 和测试流的独立解码能力")
	}
	var result struct {
		Streams []struct {
			Codec string `json:"codec_name"`
		}
		Frames []struct {
			Key           int `json:"key_frame"`
			Width, Height int
		}
	}
	if json.Unmarshal(out, &result) != nil || len(result.Streams) != 1 || len(result.Frames) == 0 {
		t.Fatal("未解码出视频帧")
	}
	codec, first := result.Streams[0].Codec, result.Frames[0]
	if (codec != "h264" && codec != "hevc") || first.Key != 1 || first.Width <= 0 || first.Height <= 0 {
		t.Fatal("测试流首帧必须是有效的 H.264 或 H.265 关键帧")
	}
	t.Logf("%s %dx%d", codec, first.Width, first.Height)
}
