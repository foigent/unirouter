package mediajob

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uniroute/unirouter/internal/endpointprotocol"
)

func TestReportedMediaPriceQuantityDistinguishesZeroAndMissing(t *testing.T) {
	meter := endpointprotocol.UnitOutputTokens
	zero := endpointprotocol.UnitObservation{Class: meter, Quantity: "0", Authority: "provider_reported",
		Finality: "final", ChargeState: endpointprotocol.ChargeObservedOnly}
	quantity, ok := reportedMediaPriceQuantity(endpointprotocol.Outcome{Units: []endpointprotocol.UnitObservation{zero}}, string(meter))
	require.True(t, ok)
	require.Zero(t, quantity)
	for _, units := range [][]endpointprotocol.UnitObservation{nil, {zero, zero}} {
		_, ok := reportedMediaPriceQuantity(endpointprotocol.Outcome{Units: units}, string(meter))
		require.False(t, ok)
	}
	for _, invalid := range []string{"-1", "00", "+0"} {
		bad := zero
		bad.Quantity = invalid
		_, ok := reportedMediaPriceQuantity(endpointprotocol.Outcome{Units: []endpointprotocol.UnitObservation{bad}}, string(meter))
		require.False(t, ok)
	}
	unverified := zero
	unverified.Authority = "estimated"
	_, ok = reportedMediaPriceQuantity(endpointprotocol.Outcome{Units: []endpointprotocol.UnitObservation{unverified}}, string(meter))
	require.False(t, ok)
}
