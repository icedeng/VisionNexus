//go:build !linux && !darwin

package controller

import (
	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
	"time"
)

type processSampler struct{}

func (*processSampler) sample(time.Time) (*float64, *protocol.Decimal) { return nil, nil }
