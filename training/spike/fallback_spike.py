"""Throwaway spike for #79: what share of tickets can the small model keep at a target error?

Fine-tunes mmBERT-small on `train`, fits a temperature on `calib`, runs split conformal on
`calib` for each epsilon, and reports kept / rule / LLM shares and errors on `test`.
Not production code and not part of `make test`; the pure logic lives in conformal.py.

Run from training/:  uv run --group spike python -m spike.fallback_spike
"""

from __future__ import annotations

import argparse
import hashlib
import platform
import time
from datetime import date
from pathlib import Path

import torch
import transformers
import yaml
from huggingface_hub import hf_hub_download
from torch.nn.functional import cross_entropy, softmax
from transformers import (
    AutoModelForSequenceClassification,
    AutoTokenizer,
    get_linear_schedule_with_warmup,
)

from spike.conformal import (
    check_no_leakage,
    conformal_qhat,
    drop_test_duplicates,
    load_splits,
    summarise,
)

MODEL = "jhu-clsp/mmBERT-small"
REVISION = "abc32620dd4f6ab06f5fbe905dc25f310618e09f"
EPSILONS = (0.01, 0.02, 0.05)
COLUMNS = (
    "ε",
    "q̂",
    "Kept by small model",
    "Error on kept",
    "Fixed rule (handoff)",
    "Sent to LLM (f)",
    "Set coverage",
    "Critical recall",
)
HEADER = "| " + " | ".join(COLUMNS) + " |\n|" + "---|" * len(COLUMNS)
ROOT = Path(__file__).resolve().parents[2]


def seed_everything(seed: int) -> None:
    torch.manual_seed(seed)


def device() -> torch.device:
    if torch.backends.mps.is_available():
        return torch.device("mps")
    return torch.device("cpu")


def weights_sha256() -> str:
    path = hf_hub_download(MODEL, "pytorch_model.bin", revision=REVISION)
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


@torch.no_grad()
def logits_for(model, tok, texts: list[str], dev: torch.device, max_len: int) -> torch.Tensor:
    model.eval()
    out = []
    for i in range(0, len(texts), 128):
        enc = tok(
            texts[i : i + 128],
            padding="max_length",  # one shape: MPS caches a graph per shape
            truncation=True,
            max_length=max_len,
            return_tensors="pt",
        ).to(dev)
        out.append(model(**enc).logits.float().cpu())
    return torch.cat(out)


def fit_temperature(logits: torch.Tensor, labels: torch.Tensor) -> float:
    grid = torch.linspace(0.5, 5.0, 91)
    losses = [cross_entropy(logits / t, labels).item() for t in grid]
    return float(grid[min(range(len(losses)), key=losses.__getitem__)])


def train(model, tok, rows, dev, args) -> None:
    opt = torch.optim.AdamW(model.parameters(), lr=args.lr, weight_decay=0.01)
    steps = args.epochs * ((len(rows) + args.batch - 1) // args.batch)
    sched = get_linear_schedule_with_warmup(opt, int(0.06 * steps), steps)
    gen = torch.Generator().manual_seed(args.seed)
    model.train()
    for epoch in range(args.epochs):
        order = torch.randperm(len(rows), generator=gen).tolist()
        total = 0.0
        for i in range(0, len(order), args.batch):
            batch = [rows[j] for j in order[i : i + args.batch]]
            enc = tok(
                [r.text for r in batch],
                padding="max_length",  # one shape: MPS caches a graph per shape
                truncation=True,
                max_length=args.max_len,
                return_tensors="pt",
            ).to(dev)
            labels = torch.tensor([r.label_id for r in batch], device=dev)
            loss = model(**enc, labels=labels).loss
            loss.backward()
            opt.step()
            sched.step()
            opt.zero_grad()
            total += loss.item() * len(batch)
            step = i // args.batch + 1
            if step % 50 == 0:
                print(f"epoch {epoch + 1} step {step}: loss {loss.item():.4f}", flush=True)
        if dev.type == "mps":
            torch.mps.empty_cache()
        print(f"epoch {epoch + 1}: train loss {total / len(rows):.4f}", flush=True)


def decision(llm_share: float) -> str:
    """Provisional go / adjust / stop against docs/cost-model.md.

    Savings of at least 30% need f <= 0.70 - r, where r = C_small / C_llm.
    """
    if llm_share <= 0.60:
        return (
            f"**Go (provisional).** At ε = 0.02 the LLM gets {llm_share:.1%} of tickets. "
            "That meets the 30% savings rule for any small-model cost share r ≤ "
            f"{0.70 - llm_share:.2f}, which Phase 3 must confirm by measuring C_small."
        )
    if llm_share <= 0.70:
        return (
            f"**Adjust.** At ε = 0.02 the LLM gets {llm_share:.1%} of tickets. Savings reach 30% "
            f"only if r ≤ {0.70 - llm_share:.2f}; measure C_small early and try a better small "
            "model before building the Rust serving path."
        )
    return (
        f"**Stop or rethink.** At ε = 0.02 the LLM gets {llm_share:.1%} of tickets, above the "
        "70% ceiling: the router cannot save 30% against Opus 5.5 at any server cost. "
        "Try a larger ε with stated risk or a better small model, or say so in the README."
    )


def main() -> int:
    ap = argparse.ArgumentParser(description="Fallback spike for #79")
    ap.add_argument("--epochs", type=int, default=3)
    ap.add_argument("--lr", type=float, default=5e-5)
    ap.add_argument("--batch", type=int, default=32)
    ap.add_argument("--max-len", type=int, default=64)
    ap.add_argument("--seed", type=int, default=42)
    args = ap.parse_args()

    started = time.time()
    seed_everything(args.seed)
    splits = load_splits(ROOT / "data" / "splits")
    train_rows, dropped = drop_test_duplicates(splits["train"], splits["test"])
    calib, test = splits["calib"], splits["test"]
    check_no_leakage(train_rows, calib, test)

    labels = sorted({r.label for r in splits["train"]}, key=lambda name: name)
    id_of = {r.label: r.label_id for r in splits["train"]}
    policy = yaml.safe_load((ROOT / "policy" / "policy.yaml").read_text(encoding="utf-8"))
    critical = {id_of[name] for name in policy["critical_intents"]}

    dev = device()
    sha = weights_sha256()
    tok = AutoTokenizer.from_pretrained(MODEL, revision=REVISION, trust_remote_code=False)
    model = AutoModelForSequenceClassification.from_pretrained(
        MODEL,
        revision=REVISION,
        num_labels=len(labels),
        use_safetensors=False,
        weights_only=True,
        trust_remote_code=False,
    ).to(dev)

    train(model, tok, train_rows, dev, args)

    calib_y = torch.tensor([r.label_id for r in calib])
    test_y = [r.label_id for r in test]
    calib_logits = logits_for(model, tok, [r.text for r in calib], dev, args.max_len)
    test_logits = logits_for(model, tok, [r.text for r in test], dev, args.max_len)
    temp = fit_temperature(calib_logits, calib_y)
    calib_p = softmax(calib_logits / temp, dim=-1)
    test_p = softmax(test_logits / temp, dim=-1).tolist()
    top1 = sum(
        max(range(len(p)), key=p.__getitem__) == y for p, y in zip(test_p, test_y, strict=True)
    )

    true_calib = calib_p[torch.arange(len(calib)), calib_y].tolist()
    rows = []
    for eps in EPSILONS:
        qhat = conformal_qhat(true_calib, eps)
        rows.append((eps, qhat, summarise(test_p, test_y, qhat, critical)))

    llm_at_2 = next(s["llm_share"] for eps, _, s in rows if eps == 0.02)
    out = ROOT / "results" / f"spike_fallback_{date.today().isoformat()}.md"
    out.parent.mkdir(exist_ok=True)
    table = "\n".join(
        f"| {eps:.2f} | {qhat:.4f} | {s['kept_share']:.1%} | {s['kept_error']:.2%} | "
        f"{s['rule_share']:.1%} | {s['llm_share']:.1%} | {s['coverage']:.1%} | "
        f"{s['critical_recall']:.1%} |"
        for eps, qhat, s in rows
    )
    out.write_text(
        f"""# Fallback spike, {date.today().isoformat()} (#79)

Generated by `training/spike/fallback_spike.py`. Banking77 `test`, {len(test)} tickets.

{HEADER}
{table}

- Top-1 accuracy of the small model on `test` (all tickets): {top1 / len(test):.2%}.
- Temperature fitted on `calib` (NLL grid search): {temp:.2f}.
- Split conformal on `calib` (n = {len(calib)}), score 1 − p(true label), finite-sample rank.
- A ticket is kept when its set has one label and no critical intent is the top label or in the set.

## Decision

{decision(llm_at_2)}

Conformal guarantees set coverage of at least 1 − ε on average, not error on the kept
tickets. The kept-ticket error is reported as measured; where it is above ε, the gap is the
difference between those two quantities and is what Phase 4's risk-control threshold must close.

Hinglish: not run. The 50-ticket draft set (#26) does not exist yet.

## Run details

- Model: `{MODEL}` at revision `{REVISION}`, `pytorch_model.bin` SHA-256 `{sha}`,
  loaded with `weights_only=True`, `trust_remote_code=False`.
- Training: {args.epochs} epochs, lr {args.lr}, batch {args.batch}, max length {args.max_len},
  seed {args.seed}, AdamW, linear schedule with 6% warm-up.
- Data: `train` minus {dropped} rows whose text also appears in `test` (upstream Banking77
  duplicates); `calib` and `test` unchanged. Manifest SHA-256 and leakage checks passed.
- Environment: {platform.machine()} {platform.system()}, device `{dev}`, torch {torch.__version__},
  transformers {transformers.__version__}. Wall time {(time.time() - started) / 60:.1f} min.
- LLM calls: none.
""",
        encoding="utf-8",
    )
    print(f"wrote {out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
