package enterprisefinance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/uniroute/unirouter/internal/endpointprotocol"
	"github.com/uniroute/unirouter/internal/modeloperation"
	"github.com/uniroute/unirouter/internal/money"
)

// CustomerMediaPriceScope identifies a billable media contract within an
// independently approved project price table.
type CustomerMediaPriceScope struct {
	MediaOperation  string `json:"media_operation"`
	Protocol        string `json:"protocol_profile"`
	ProtocolVersion string `json:"protocol_version"`
	UpstreamModel   string `json:"upstream_model"`
	Region          string `json:"region"`
	SizeClass       string `json:"size_class"`
	FundingSource   string `json:"funding_source"`
}

const MediaCashFunding = "prepaid_cash"

type MediaPriceMeter struct {
	Class           endpointprotocol.UnitClass
	MaximumQuantity int64
}

type mediaPriceRule struct {
	scope    CustomerMediaPriceScope
	provider string
	origin   func(string) bool
	meter    MediaPriceMeter
}

var mediaPriceRules = []mediaPriceRule{
	{
		scope:    CustomerMediaPriceScope{"text_to_image", endpointprotocol.ProfileDashScopeQwenImage, "1.0.0", endpointprotocol.DashScopeQwenImage30, "cn-beijing", "1k", MediaCashFunding},
		provider: "dashscope", origin: endpointprotocol.IsDashScopeBeijingMediaOrigin,
		meter: MediaPriceMeter{endpointprotocol.UnitOutputImages, 1},
	},
	{
		scope:    CustomerMediaPriceScope{"text_to_image", endpointprotocol.ProfileDashScopeQwenImage, "1.0.0", endpointprotocol.DashScopeQwenImage30Pro, "cn-beijing", "1k", MediaCashFunding},
		provider: "dashscope", origin: endpointprotocol.IsDashScopeBeijingMediaOrigin,
		meter: MediaPriceMeter{endpointprotocol.UnitOutputImages, 1},
	},
	{
		scope:    CustomerMediaPriceScope{"image_to_text", endpointprotocol.ProfileDeepSeekOCR, "1.0.0", endpointprotocol.DeepSeekOCR, "cn", "single-page", MediaCashFunding},
		provider: "deepseek", origin: func(base string) bool { return strings.TrimSuffix(base, "/") == endpointprotocol.DeepSeekOCROrigin },
		meter: MediaPriceMeter{endpointprotocol.UnitRecognizedPages, 1},
	},
	{
		scope:    CustomerMediaPriceScope{"text_to_video", endpointprotocol.ProfileDashScopeWanVideo, "1.0.0", endpointprotocol.DashScopeWanVideo, "cn-beijing", "480p-2s", MediaCashFunding},
		provider: "dashscope", origin: endpointprotocol.IsDashScopeBeijingMediaOrigin,
		meter: MediaPriceMeter{endpointprotocol.UnitOutputVideoDurationMS, 2000},
	},
	{
		scope:    CustomerMediaPriceScope{"text_to_video", endpointprotocol.ProfileMiniMaxH3Video, "1.0.0", endpointprotocol.MiniMaxH3Video, "cn", "768p-4s", MediaCashFunding},
		provider: "minimax", origin: miniMaxVideoPriceOrigin,
		meter: MediaPriceMeter{endpointprotocol.UnitOutputVideoDurationMS, 4000},
	},
	{
		scope:    CustomerMediaPriceScope{"text_to_video", endpointprotocol.ProfileMiniMaxH3Video, "1.0.0", endpointprotocol.MiniMaxH3HighspeedVideo, "cn", "768p-4s", MediaCashFunding},
		provider: "minimax", origin: miniMaxVideoPriceOrigin,
		meter: MediaPriceMeter{endpointprotocol.UnitOutputVideoDurationMS, 4000},
	},
	{
		scope:    CustomerMediaPriceScope{"text_to_video", endpointprotocol.ProfileMiniMaxH3Video, "1.0.0", endpointprotocol.MiniMaxH3LiteVideo, "cn", "768p-4s", MediaCashFunding},
		provider: "minimax", origin: miniMaxVideoPriceOrigin,
		meter: MediaPriceMeter{endpointprotocol.UnitOutputVideoDurationMS, 4000},
	},
	{
		scope:    CustomerMediaPriceScope{"speech_to_text", endpointprotocol.ProfileMiniMaxASR, "1.0.0", endpointprotocol.MiniMaxASR, "cn", "short-inline-wav", MediaCashFunding},
		provider: "minimax", origin: func(base string) bool { return miniMaxVideoPriceOrigin(strings.TrimSuffix(base, "/")) },
		meter: MediaPriceMeter{endpointprotocol.UnitInputAudioDurationMS, 3000},
	},
	{
		scope:    CustomerMediaPriceScope{"text_to_speech", endpointprotocol.ProfileMiniMaxTTS, "1.0.0", endpointprotocol.MiniMaxTTS, "cn", "short-text", MediaCashFunding},
		provider: "minimax", origin: func(base string) bool { return miniMaxVideoPriceOrigin(strings.TrimSuffix(base, "/")) },
		meter: MediaPriceMeter{endpointprotocol.UnitInputBillableChars, 2 * endpointprotocol.MediaTTSMaxTextBytes},
	},
	{
		scope:    CustomerMediaPriceScope{"speech_to_text", endpointprotocol.ProfileDashScopeASR, "1.0.0", endpointprotocol.DashScopeASR, "cn-beijing", "short-inline-wav", MediaCashFunding},
		provider: "dashscope", origin: endpointprotocol.IsDashScopeBeijingMediaOrigin,
		meter: MediaPriceMeter{endpointprotocol.UnitInputTokens, mediaTokenAuthorizationLimit},
	},
	{
		scope:    CustomerMediaPriceScope{"text_to_speech", endpointprotocol.ProfileDashScopeTTS, "1.0.0", endpointprotocol.DashScopeTTS, "cn-beijing", "short-text", MediaCashFunding},
		provider: "dashscope", origin: endpointprotocol.IsDashScopeBeijingMediaOrigin,
		meter: MediaPriceMeter{endpointprotocol.UnitInputTokens, mediaTokenAuthorizationLimit},
	},
	{
		scope:    CustomerMediaPriceScope{"image_to_text", endpointprotocol.ProfileGLMOCR, "1.0.0", endpointprotocol.GLMOCR, "cn", "single-page", MediaCashFunding},
		provider: "glm", origin: func(base string) bool { return strings.TrimSuffix(base, "/") == endpointprotocol.GLMChinaMediaOrigin },
		meter: MediaPriceMeter{endpointprotocol.UnitInputTokens, mediaTokenAuthorizationLimit},
	},
}

// This is a customer authorization limit per direction, not a claimed provider
// maximum. An over-limit response remains deliverable with pricing pending.
const mediaTokenAuthorizationLimit = 100_000

func miniMaxVideoPriceOrigin(base string) bool {
	return base == endpointprotocol.MiniMaxChinaImageOrigin
}

// MediaPriceInput matches the admitted native shape and published route. Price
// rows cannot select an alternative upstream, variant, or provider origin.
func MediaPriceInput(operation, protocol, version, upstream, region, provider, baseURL string) (CustomerMediaPriceScope, bool) {
	for _, rule := range mediaPriceRules {
		s := rule.scope
		if s.MediaOperation == operation && s.Protocol == protocol && s.ProtocolVersion == version &&
			s.UpstreamModel == upstream && s.Region == region && rule.provider == provider && rule.origin(baseURL) {
			return s, true
		}
	}
	return CustomerMediaPriceScope{}, false
}

// CustomerMediaPriceMeters returns the exhaustive, ordered meters for the
// permitted shape. A returned provider observation need not be a billable meter.
func CustomerMediaPriceMeters(scope CustomerMediaPriceScope) []MediaPriceMeter {
	for _, rule := range mediaPriceRules {
		if scope == rule.scope {
			if rule.meter.Class == endpointprotocol.UnitInputTokens {
				return []MediaPriceMeter{rule.meter, {endpointprotocol.UnitOutputTokens, mediaTokenAuthorizationLimit}}
			}
			return []MediaPriceMeter{rule.meter}
		}
	}
	return nil
}

// CustomerMediaAuthorization binds the approved components by their meter,
// in frozen meter order. Sum independently ceiled hold components to cover
// the aggregate exact cost even across fractional micro-CNY units.
func CustomerMediaAuthorization(scope CustomerMediaPriceScope, entries []RateComponent) ([]MediaPriceMeter, []money.UnitComponent, int64, error) {
	meters := CustomerMediaPriceMeters(scope)
	if len(meters) == 0 || len(entries) != len(meters) {
		return nil, nil, 0, invalid("customer_media_price_scope")
	}
	byMeter := make(map[string]RateComponent, len(entries))
	for _, entry := range entries {
		if _, exists := byMeter[entry.Meter]; exists {
			return nil, nil, 0, invalid("customer_media_price_scope")
		}
		byMeter[entry.Meter] = entry
	}
	var hold int64
	components := make([]money.UnitComponent, 0, len(meters))
	for _, meter := range meters {
		rate, ok := byMeter[string(meter.Class)]
		if !ok {
			return nil, nil, 0, invalid("customer_media_price_scope")
		}
		component, err := customerMediaComponent(rate, meter.MaximumQuantity)
		if err != nil {
			return nil, nil, 0, err
		}
		ceiling, err := money.EstimateUnitHold(component, "1")
		if err != nil {
			return nil, nil, 0, err
		}
		if ceiling > math.MaxInt64-hold {
			return nil, nil, 0, money.ErrOverflow
		}
		hold += ceiling
		components = append(components, component)
	}
	return meters, components, hold, nil
}

func validateCustomerMediaPrice(scope CustomerMediaPriceScope, entries []RateComponent) error {
	_, _, _, err := CustomerMediaAuthorization(scope, entries)
	return err
}

// customerMediaComponent preserves the unit denominator until final rounding.
func customerMediaComponent(rate RateComponent, quantity int64) (money.UnitComponent, error) {
	amount, err := strconv.ParseInt(rate.Amount.ValueMinor, 10, 64)
	if err != nil || amount < 0 || strconv.FormatInt(amount, 10) != rate.Amount.ValueMinor ||
		rate.Amount.Currency != "CNY" || rate.Amount.Scale != requestPricingScale {
		return money.UnitComponent{}, invalid("customer_media_price_amount")
	}
	unit, err := strconv.ParseInt(rate.UnitQuantity, 10, 64)
	if err != nil || unit <= 0 || strconv.FormatInt(unit, 10) != rate.UnitQuantity || quantity < 0 {
		return money.UnitComponent{}, invalid("customer_media_price_units")
	}
	return money.UnitComponent{Quantity: quantity, AmountMicros: amount, UnitQuantity: unit}, nil
}

// ResolveProjectMediaPriceTx resolves only the exact explicit project binding.
// Lookup and persistence of the resulting authorization share the job's
// creation transaction. The terminal path consumes the frozen result.
func ResolveProjectMediaPriceTx(ctx context.Context, tx pgx.Tx, orgID, projectID int64, model string, scope CustomerMediaPriceScope, at time.Time) (CustomerPriceSelection, error) {
	if orgID <= 0 || projectID <= 0 || model == "" || !validTime(at) {
		return CustomerPriceSelection{}, ErrRequestPricingNotReady
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		fmt.Sprintf("customer-price-binding:%d:%d", orgID, projectID)); err != nil {
		return CustomerPriceSelection{}, err
	}
	binding := CustomerPriceBinding{OrgID: orgID, ProjectID: projectID}
	table := CustomerPriceTable{OrgID: orgID}
	var entries []byte
	err := tx.QueryRow(ctx, `
		SELECT b.revision,b.table_ref,b.table_version,t.effective_from,t.effective_to,t.entries
		FROM (
		    SELECT revision,table_ref,table_version FROM customer_price_binding_versions
		    WHERE org_id=$1 AND scope_project_id=$2 AND bound_at<=$3
		    ORDER BY revision DESC LIMIT 1
		) b
		JOIN customer_price_table_versions t
		  ON t.org_id=$1 AND t.table_ref=b.table_ref AND t.version=b.table_version
		WHERE t.approved_at<=$3 AND t.approved_by IS NOT NULL AND t.effective_from<=$3
		  AND (t.effective_to IS NULL OR t.effective_to>$3)
		  AND EXISTS (SELECT 1 FROM projects WHERE org_id=$1 AND id=$2 AND status='active')`,
		orgID, projectID, at.UTC().Truncate(time.Microsecond)).Scan(&binding.Revision, &binding.TableRef,
		&binding.TableVersion, &table.EffectiveFrom, &table.EffectiveTo, &entries)
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerPriceSelection{}, ErrRequestPricingNotReady
	}
	if err != nil {
		return CustomerPriceSelection{}, err
	}
	table.Ref, table.Version = binding.TableRef, binding.TableVersion
	if err := json.Unmarshal(entries, &table.Entries); err != nil {
		return CustomerPriceSelection{}, err
	}
	table, err = normalizeCustomerPriceTable(table)
	if err != nil {
		return CustomerPriceSelection{}, err
	}
	for _, entry := range table.Entries {
		if entry.PublicModel == model && entry.Operation == modeloperation.IDMediaJobs &&
			entry.Media != nil && *entry.Media == scope {
			return CustomerPriceSelection{Binding: binding, Rate: entry, Tier: CustomerPricingTierStandard,
				EffectiveFrom: table.EffectiveFrom, EffectiveTo: table.EffectiveTo}, nil
		}
	}
	return CustomerPriceSelection{}, ErrRequestPricingNotReady
}
