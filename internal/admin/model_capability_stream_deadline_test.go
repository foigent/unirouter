package admin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	publication "github.com/uniroute/unirouter/internal/modelcapabilitypublication"
	qualification "github.com/uniroute/unirouter/internal/modelcapabilityqualification"
	"github.com/uniroute/unirouter/internal/modelprofile"
)

func currentInlineCapabilityProbeFixture(t *testing.T, capability string) (*Handler, modelCapabilitySnapshot, string) {
	t.Helper()
	h, snapshot, stream := meaningfulCapabilityFixture(t)
	definitionWire, err := os.ReadFile("../../capability-bundles/deepseek-flash-inline-jpeg.json")
	require.NoError(t, err)
	bundle, err := publication.DecodeBundleV2(definitionWire)
	require.NoError(t, err)
	definition, err := modelprofile.DecodeDefinition(bundle.Definitions[0])
	require.NoError(t, err)
	for _, row := range bundle.BindingDelta {
		if row.CapabilityID != capability {
			continue
		}
		snapshot.Definition = definition
		snapshot.ExecutionProfileVersion = row.ExecutionProfileVersion
		snapshot.ProtocolProfileID = row.ProtocolProfileID
		snapshot.ProtocolProfileVersion = row.ProtocolProfileVersion
		snapshot.CapabilityID, snapshot.ProbeContractID, snapshot.ProbeContractVersion = row.CapabilityID, row.ProbeContractID, row.ProbeContractVersion
		binding := snapshot.DataBinding
		binding.ExecutionProfileVersion, binding.ProtocolProfileID, binding.ProtocolProfileVersion = row.ExecutionProfileVersion, row.ProtocolProfileID, row.ProtocolProfileVersion
		binding.CapabilityID, binding.ProbeContractID, binding.ProbeContractVersion = row.CapabilityID, row.ProbeContractID, row.ProbeContractVersion
		snapshot.DataBinding, err = qualification.BindDefinition(binding, definition)
		require.NoError(t, err)
		return h, snapshot, stream
	}
	t.Fatal("exact bound capability missing in fixture")
	return nil, modelCapabilitySnapshot{}, ""
}

type scheduledProbeBody struct {
	ctx    context.Context
	chunks []string
	gap    time.Duration
	tail   error
}

func (body *scheduledProbeBody) Close() error { return nil }
func (body *scheduledProbeBody) Read(b []byte) (int, error) {
	select {
	case <-time.After(body.gap):
	case <-body.ctx.Done():
		return 0, body.ctx.Err()
	}
	if len(body.chunks) == 0 {
		return 0, body.tail
	}
	n := copy(b, body.chunks[0])
	body.chunks[0] = body.chunks[0][n:]
	if body.chunks[0] == "" {
		body.chunks = body.chunks[1:]
	}
	return n, nil
}

func TestCurrentDeepSeekStreamProbeDeadlines(t *testing.T) {
	// Load the exact bindings outside the virtual-clock bubble.
	for _, check := range []struct {
		name    string
		gap     time.Duration
		seconds int64
		stage   string
		member  string
		wantOK  bool
	}{
		{"fast", time.Second, 4, "", "", true},
		{"steady beyond original 30 seconds", 9 * time.Second, 36, "", "", true},
		{"no response headers", 0, 30, "transport", "response_headers_timeout", false},
		{"idle read", 16 * time.Second, 15, "read", "idle_timeout", false},
		{"continuous progress hits total", 10 * time.Second, 75, "read", "total_timeout", false},
		{"caller cancellation", 2 * time.Second, 3, "read", "caller_canceled", false},
		{"caller deadline", 2 * time.Second, 3, "read", "caller_deadline", false},
		{"upstream read error", time.Second, 2, "read", "read_error", false},
		{"response byte limit", 0, 0, "read", "response_too_large", false},
	} {
		t.Run(check.name, func(t *testing.T) {
			h, snapshot, fixture := currentInlineCapabilityProbeFixture(t, modelprofile.CapabilityReasoningEffort)
			frames := strings.SplitN(fixture, "\n\n", 5)[:4]
			for i := range frames {
				frames[i] += "\n\n"
			}
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				h.SetModelDeploymentProbeHTTPDoer(canonicalOperationProbeDoerFunc(func(request *http.Request) (*http.Response, error) {
					calls++
					require.Equal(t, "https://api.deepseek.com/chat/completions", request.URL.String())
					require.Equal(t, http.MethodPost, request.Method)
					require.Nil(t, request.GetBody)
					var wire map[string]any
					require.NoError(t, json.NewDecoder(request.Body).Decode(&wire))
					require.Equal(t, true, wire["stream"])
					require.EqualValues(t, 2048, wire["max_tokens"])
					if check.name == "no response headers" {
						<-request.Context().Done()
						return nil, request.Context().Err()
					}
					chunks, tail := frames, error(io.EOF)
					switch check.name {
					case "continuous progress hits total":
						chunks = append([]string{frames[0]}, strings.Split(strings.Repeat(": alive\n\n|", 10), "|")...)
					case "upstream read error":
						chunks, tail = frames[:1], io.ErrUnexpectedEOF
					case "response byte limit":
						chunks = []string{strings.Repeat(": "+strings.Repeat("a", 1024)+"\n\n", 1100)}
					}
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}},
						Body: &scheduledProbeBody{ctx: request.Context(), chunks: append([]string(nil), chunks...), gap: check.gap, tail: tail}}, nil
				}))
				ctx := t.Context()
				if check.name == "caller cancellation" {
					child, cancel := context.WithCancel(ctx)
					defer cancel()
					time.AfterFunc(3*time.Second, cancel)
					ctx = child
				}
				if check.name == "caller deadline" {
					child, cancel := context.WithTimeout(ctx, 3*time.Second)
					defer cancel()
					ctx = child
				}
				outcome := h.executeModelCapabilityProbe(ctx, snapshot, "synthetic-native-stream")
				require.Equal(t, 1, calls)
				require.Equal(t, check.wantOK, outcome.ContractSuccess, "%+v", outcome)
				require.Equal(t, check.seconds*1000, outcome.LatencyMS)
				require.Equal(t, check.stage, outcome.DiagnosticStage)
				require.Equal(t, check.member, outcome.DiagnosticMember)
				if check.wantOK {
					require.EqualValues(t, 120, outcome.TotalTokens)
					require.Equal(t, "tool_calls", outcome.FinishReason)
				}
			})
		})
	}
}
