# 0003. Conformal risk control for the routing threshold

- Status: Accepted
- Date: 2026-12-17

## Context

The router lets the small model answer only the tickets it is sure about and sends the rest to the LLM. "Sure" needs a threshold. The threshold decides both the cost saved and the errors let through, so it must come with a stated, checkable guarantee rather than a hand-tuned number.

## Decision

Calibrate the small model with temperature scaling, then set the threshold with **conformal risk control** on a held-out calibration split, for a written target error (default 2%). At serve time the Rust core builds the prediction set `{y : 1 - p(y) <= q_hat}`; the small model answers only when the set has exactly one intent. The threshold, target and calibration details are saved in `models/threshold_vN.json`.

## Options considered

- **Conformal risk control (chosen):** gives a finite-sample guarantee on the error of tickets the small model keeps, under the assumption that calibration and live tickets are exchangeable.
- **Raw max-probability cut-off (e.g. 0.9):** rejected. Softmax scores are often miscalibrated, and a fixed cut-off gives no statement about the resulting error. It is still swept as a comparison baseline.
- **A learned router without a guarantee:** rejected as the main method. It can work well but offers no error bound; it is kept as a comparison in the evals.

## Consequences

- The guarantee holds only while live traffic resembles the calibration data; drift checks on fallback rate and coverage are needed.
- The calibration split is never used for training, and the test split is never used for calibration.
- Python computes the threshold, Rust applies it; shared test vectors keep the two in agreement.
