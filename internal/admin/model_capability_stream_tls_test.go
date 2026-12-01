package admin

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uniroute/unirouter/internal/modelprofile"
)

func TestCurrentDeepSeekStreamSelectedDefaultClientHasOneTLSSend(t *testing.T) {
	h, snapshot, stream := currentInlineCapabilityProbeFixture(t, modelprofile.CapabilityReasoningEffort)
	for _, redirect := range []bool{false, true} {
		t.Run(fmt.Sprint("redirect=", redirect), func(t *testing.T) {
			var sent atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sent.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
					t.Error("unexpected transport target")
				}
				_, _ = io.Copy(io.Discard, r.Body)
				if redirect {
					w.Header().Set("Location", "/should-never-be-sent")
					w.WriteHeader(http.StatusTemporaryRedirect)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, stream)
			}))
			defer server.Close()
			client := newSingleSendProbeHTTPClient(0)
			transport := client.Transport.(*http.Transport)
			transport.Proxy = nil
			transport.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			transport.TLSClientConfig.ServerName = server.Certificate().DNSNames[0]
			transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				if address != "api.deepseek.com:443" {
					return nil, fmt.Errorf("unexpected native address")
				}
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			}
			old := modelCapabilityStreamHTTPClient
			t.Cleanup(func() {
				modelCapabilityStreamHTTPClient = old
				transport.CloseIdleConnections()
			})
			modelCapabilityStreamHTTPClient = client
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			outcome := h.executeModelCapabilityProbe(ctx, snapshot, "synthetic-local-tls")
			require.Equal(t, int32(1), sent.Load())
			require.Equal(t, !redirect, outcome.ContractSuccess, outcome.ReasonCode)
			if redirect {
				require.Equal(t, http.StatusTemporaryRedirect, outcome.StatusCode)
			}
		})
	}
}
