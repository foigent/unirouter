package admin

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/uniroute/unirouter/internal/modelcapabilityqualification"
	"github.com/uniroute/unirouter/internal/modelprofile"
)

const (
	capabilityStreamHeaderTimeout = 30 * time.Second
	capabilityStreamIdleTimeout   = 15 * time.Second
	capabilityStreamTotalTimeout  = 75 * time.Second
)

var (
	errCapabilityStreamHeaderTimeout = errors.New("capability stream response headers timed out")
	errCapabilityStreamIdleTimeout   = errors.New("capability stream read idle timed out")
	errCapabilityStreamTotalTimeout  = errors.New("capability stream total timed out")
)

// These two current, typed contracts have separate stream lifetimes. Older
// Flash and Pro contracts retain their original request deadline.
func boundedCurrentDeepSeekCapabilityStream(snapshot modelCapabilitySnapshot) bool {
	if snapshot.ProbeContractID == modelcapabilityqualification.DeepSeekStreamFunctionToolsProbeContractID &&
		snapshot.ProbeContractVersion == modelcapabilityqualification.DeepSeekProDefaultEffortProbeVersion {
		_, err := snapshot.DataBinding.ExecutionProfile()
		return err == nil && snapshot.OperationID == modelprofile.OperationOpenAIChat &&
			snapshot.UpstreamModel == "deepseek-v4-pro" && snapshot.CapabilityID == modelprofile.CapabilityReasoningEffort
	}
	if snapshot.ProbeContractID != modelcapabilityqualification.DeepSeekProviderCompletionProbeContractID ||
		snapshot.ProbeContractVersion != modelcapabilityqualification.DeepSeekMeaningfulStreamProbeVersion {
		return false
	}
	profile, err := snapshot.DataBinding.ExecutionProfile()
	return err == nil && profile.Provider == "deepseek" && profile.ID == "deepseek.v4.1-flash.api" &&
		profile.Version == "1.2.0" && profile.ProtocolProfile == modelprofile.DeepSeekInlineJPEGProtocol &&
		snapshot.OperationID == modelprofile.OperationOpenAIChat && snapshot.UpstreamModel == "deepseek-flash"
}

// A fresh timer protects each blocked transport read. Header waiting has its
// own timer and a separate context bounds the entire call, so even streams
// sending occasional keepalives cannot live past the hard total deadline.
type capabilityStreamBody struct {
	io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   time.Duration
}

func (body capabilityStreamBody) Read(dst []byte) (int, error) {
	stop := startCapabilityStreamTimer(body.idle, body.cancel, errCapabilityStreamIdleTimeout)
	n, err := body.ReadCloser.Read(dst)
	stop()
	if cause := context.Cause(body.ctx); cause != nil {
		return 0, cause
	}
	return n, err
}

func startCapabilityStreamTimer(limit time.Duration, cancel context.CancelCauseFunc, cause error) func() {
	fired := make(chan struct{})
	timer := time.AfterFunc(limit, func() {
		cancel(cause)
		close(fired)
	})
	return func() {
		if !timer.Stop() {
			<-fired
		}
	}
}

func capabilityStreamDeadlineMember(ctx context.Context) string {
	switch {
	case errors.Is(context.Cause(ctx), errCapabilityStreamHeaderTimeout):
		return "response_headers_timeout"
	case errors.Is(context.Cause(ctx), errCapabilityStreamIdleTimeout):
		return "idle_timeout"
	case errors.Is(context.Cause(ctx), errCapabilityStreamTotalTimeout):
		return "total_timeout"
	case errors.Is(ctx.Err(), context.Canceled):
		return "caller_canceled"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "caller_deadline"
	default:
		return ""
	}
}
