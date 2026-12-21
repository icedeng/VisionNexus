package recordingcache

import (
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/core/records"
)

var _ recording.RecordingStorer = (*Recording)(nil)

type Recording struct {
	records.Cached[recording.Recording]
}
