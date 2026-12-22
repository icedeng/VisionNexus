package ipc

import (
	"context"
	"strings"

	"github.com/ixugo/goddd/pkg/reason"
)

func (c Core) PTZControl(ctx context.Context, channelID string, in *PTZControlInput) error {
	if in == nil {
		return reason.ErrBadRequest.WithMsg("invalid ptz request")
	}
	target, err := c.resolveChannelTarget(ctx, channelID)
	if err != nil {
		return err
	}
	ptz, ok := target.protocol.(PTZCapable)
	if !ok {
		return reason.ErrBadRequest.WithMsg("protocol does not support ptz")
	}

	in.Action = strings.ToLower(strings.TrimSpace(in.Action))
	if in.Action == "" {
		return reason.ErrBadRequest.WithMsg("action is required")
	}
	if strings.Contains(in.Action, "preset") && (in.Preset < 1 || in.Preset > 255) {
		return reason.ErrBadRequest.WithMsg("preset must be in [1,255]")
	}
	if in.Speed == 0 {
		in.Speed = 40
	}
	if in.Timeout <= 0 {
		in.Timeout = 6
	}

	return CoordinatePTZ(ctx, channelID, func(callCtx context.Context) error {
		return ptz.PTZControl(callCtx, target.device, target.channel, in)
	})
}
