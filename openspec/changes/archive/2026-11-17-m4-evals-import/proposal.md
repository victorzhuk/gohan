# Proposal

## Why

The release contract describes importing feedback and excluding operator turns, but the import options do not exist. The documented import signature differs from the shipped function. The score metric registration also omits the specified `variant` label.

## What Changes

- Add feedback selection and explicit operator inclusion to `std/evals` import.
- Read feedback through `stores.FeedbackStore` and identify operator content by its takeover origin.
- Correct the release contract to match the shipped import signature and register the score metric with `flow`, `variant` and `judge` labels.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `release`: feedback-derived cases, operator-turn handling, import signature and score metric labels.

## Impact

The change affects `std/evals` and the release specification. It adds no required store methods. ADR-0194 records the import and metric decisions.
