package mediajob

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/uniroute/unirouter/internal/endpointprotocol"
	"github.com/uniroute/unirouter/internal/enterprisefinance"
	"github.com/uniroute/unirouter/internal/money"
)

func reserveMediaPriceTx(ctx context.Context, tx pgx.Tx, job Job, scope enterprisefinance.CustomerMediaPriceScope) error {
	price, err := enterprisefinance.ResolveProjectMediaPriceTx(ctx, tx, job.Scope.OrgID, job.Scope.ProjectID, job.RoutingModel, scope, job.CreatedAt)
	if errors.Is(err, enterprisefinance.ErrRequestPricingNotReady) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve project media price: %w", err)
	}
	meters, components, hold, err := enterprisefinance.CustomerMediaAuthorization(scope, price.Rate.Components)
	if err != nil {
		return err
	}
	primary := components[0]
	var outputMaximum, outputAmount, outputUnit *int64
	if len(components) == 2 {
		outputMaximum = &components[1].Quantity
		outputAmount = &components[1].AmountMicros
		outputUnit = &components[1].UnitQuantity
	}
	if hold > 0 {
		tag, err := tx.Exec(ctx, `UPDATE wallets
			SET balance_micros=balance_micros-$2, frozen_micros=frozen_micros+$2, updated_at=$3
			WHERE org_id=$1 AND currency='CNY' AND balance_micros >= $2`, job.Scope.OrgID, hold, job.CreatedAt)
		if err != nil {
			return fmt.Errorf("reserve media customer cash: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return domainError(ErrInsufficientFunds, "insufficient_media_cash_balance")
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO async_media_customer_reservations
		(job_id,org_id,project_id,request_id,table_ref,table_version,binding_revision,upstream_model,
		protocol_profile,protocol_version,size_class,meter,maximum_quantity,
		amount_per_unit_micros,unit_quantity,ceiling_micros,state,created_at,
		output_tokens_maximum_quantity,output_tokens_amount_per_unit_micros,output_tokens_unit_quantity)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,'reserved',$17,$18,$19,$20)`,
		job.JobID, job.Scope.OrgID, job.Scope.ProjectID, job.RequestID, price.Binding.TableRef,
		price.Binding.TableVersion, price.Binding.Revision, scope.UpstreamModel, scope.Protocol, scope.ProtocolVersion,
		scope.SizeClass, meters[0].Class, primary.Quantity, primary.AmountMicros, primary.UnitQuantity, hold, job.CreatedAt,
		outputMaximum, outputAmount, outputUnit)
	if err != nil {
		return fmt.Errorf("record media customer reservation: %w", err)
	}
	_, err = tx.Exec(ctx, `UPDATE async_media_jobs SET customer_price_reserved=true
		WHERE job_id=$1 AND org_id=$2 AND project_id=$3`, job.JobID, job.Scope.OrgID, job.Scope.ProjectID)
	return err
}

func reportedMediaPriceQuantity(outcome endpointprotocol.Outcome, meter string) (int64, bool) {
	var quantity int64
	found := false
	for _, unit := range outcome.Units {
		if string(unit.Class) != meter {
			continue
		}
		value, err := strconv.ParseInt(unit.Quantity, 10, 64)
		if found || err != nil || value < 0 || strconv.FormatInt(value, 10) != unit.Quantity ||
			unit.Authority != "provider_reported" || unit.Finality != "final" || unit.ChargeState != endpointprotocol.ChargeObservedOnly {
			return 0, false
		}
		quantity, found = value, true
	}
	return quantity, found
}

// finalizeMediaPriceTx runs after the storage writer has won the terminal job
// update. Only its original, transactionally frozen customer funds may move.
func finalizeMediaPriceTx(ctx context.Context, tx pgx.Tx, job Job, result *PersistedResult, now time.Time) (*int64, *int64, error) {
	if !job.customerPriceReserved {
		return nil, nil, nil
	}
	var component money.UnitComponent
	var hold int64
	var upstream, protocol, meter string
	var maxQuantity int64
	var outputMaximum, outputAmount, outputUnit *int64
	err := tx.QueryRow(ctx, `SELECT upstream_model,protocol_profile,meter,maximum_quantity,amount_per_unit_micros,unit_quantity,ceiling_micros,
		output_tokens_maximum_quantity,output_tokens_amount_per_unit_micros,output_tokens_unit_quantity
		FROM async_media_customer_reservations
		WHERE job_id=$1 AND org_id=$2 AND project_id=$3 AND request_id=$4 AND state='reserved' FOR UPDATE`,
		job.JobID, job.Scope.OrgID, job.Scope.ProjectID, job.RequestID).
		Scan(&upstream, &protocol, &meter, &maxQuantity, &component.AmountMicros, &component.UnitQuantity, &hold, &outputMaximum, &outputAmount, &outputUnit)
	if err != nil {
		return nil, nil, fmt.Errorf("read original media reservation: %w", err)
	}
	var amount, reportedSettlement *int64
	state, reason := "released", "job_not_delivered"
	charged := int64(0)
	if result != nil {
		reason = "provider_units_unconfirmed"
		quantity, reported := reportedMediaPriceQuantity(result.Outcome, meter)
		withinMaximum := quantity <= maxQuantity
		component.Quantity = quantity
		components := []money.UnitComponent{component}
		if outputMaximum != nil {
			output, outputReported := reportedMediaPriceQuantity(result.Outcome, string(endpointprotocol.UnitOutputTokens))
			withinMaximum = withinMaximum && output <= *outputMaximum
			reported = reported && outputReported
			components = append(components, money.UnitComponent{
				Quantity: output, AmountMicros: *outputAmount, UnitQuantity: *outputUnit,
			})
		}
		// CompleteSuccess has already run ValidateMediaOutcome against the
		// admitted job profile, including the provider-specific unit constraints.
		if upstream == result.MappedModel && protocol == result.Outcome.ProfileID && reported {
			reason = "customer_authorization_exceeded"
			if withinMaximum {
				calculated, err := money.CalculateUnits(components...)
				if err != nil {
					return nil, nil, err
				}
				if calculated.TotalMicros <= hold {
					charged = calculated.TotalMicros
					amount = &charged
					state, reason = "settled", ""
				}
			}
		}
	}
	var balanceAfter *int64
	if hold > 0 {
		err := tx.QueryRow(ctx, `UPDATE wallets
			SET balance_micros=balance_micros+$2-$3,frozen_micros=frozen_micros-$2,
			    total_spent_micros=total_spent_micros+$3,updated_at=$4
			WHERE org_id=$1 AND currency='CNY' AND frozen_micros >= $2 RETURNING balance_micros`,
			job.Scope.OrgID, hold, charged, now).Scan(&balanceAfter)
		if err != nil {
			return nil, nil, fmt.Errorf("finalize media customer cash: %w", err)
		}
	}
	if amount != nil {
		var settlementID int64
		err := tx.QueryRow(ctx, `INSERT INTO transactions
			(request_id,org_id,type,status,amount_micros,balance_after_micros,note,created_at)
			VALUES ($1,$2,'settle','completed',$3,$4,'Async media project customer settlement',$5)
			RETURNING id`, job.RequestID, job.Scope.OrgID, charged, balanceAfter, now).Scan(&settlementID)
		if err != nil {
			return nil, nil, fmt.Errorf("record media wallet settlement: %w", err)
		}
		reportedSettlement = &settlementID
	}
	_, err = tx.Exec(ctx, `UPDATE async_media_customer_reservations
		SET state=$2, finalized_at=$3, settlement_id=$4, release_reason=$5 WHERE job_id=$1 AND state='reserved'`,
		job.JobID, state, now, reportedSettlement, reason)
	return amount, reportedSettlement, err
}
