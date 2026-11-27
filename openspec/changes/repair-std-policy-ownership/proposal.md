# Repair standard policy accounting and ownership

## Why

Hedge accounting loses the run ledger and can charge the wrong attempt. Chain validation rejects two user slots.

## What Changes

- Charge each hedge attempt to the originating run at its served endpoint's price, including fallback winners.
- Allow both `KindUser` slots in tool and model chains.
- Preserve the `chains` retry and failover table while sharing the common eligibility rule.
- Preserve verbatim taint matching and bind the redaction collision invariant.
- Make missing-grant-store refusal match `ErrGrantRefused` and retain `ErrInputInvalid`. Distinguish requested audit values from capped store expiry.
- Share ledger pricing with online judge accounting. Preserve immediate judge retries.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `chains`, `model`: hedge charges, user slots and retry rules.
- `redaction`, `permission`, `release`: collision refusal, grant caps and judge pricing.

## Impact

ADR-0218 records ownership. Record public API changes as v0 breaks.
