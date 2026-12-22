"""Download Banking77, freeze the train/calib/test splits and write a SHA-256 manifest.

Run with `make data`. The download is pinned to one dataset revision and each raw file is
checked against a pinned SHA-256 before it is read. The split logic is pure and offline.
"""

from __future__ import annotations

import hashlib
import json
import random
import sys
import urllib.request
from collections import defaultdict
from collections.abc import Iterable, Sequence
from dataclasses import dataclass
from pathlib import Path

import pyarrow.parquet as pq

REPO_ROOT = Path(__file__).resolve().parent.parent
RAW_DIR = REPO_ROOT / "data" / "raw"
SPLITS_DIR = REPO_ROOT / "data" / "splits"

DATASET = "PolyAI/banking77"
REVISION = "1846984189f2bc0ac51c6fc3a600fa9e1714e0c6"
LICENSE = "CC-BY-4.0"
RAW_FILES = {
    "train": (
        "data/train-00000-of-00001.parquet",
        "8dc89b87a188509c42cce5a086e8f7c1ff4a225bdd9ae3f23e6cdfa5806e363a",
    ),
    "test": (
        "data/test-00000-of-00001.parquet",
        "1f40f777c33f0edfa6c530ff84fe2878db6490838c12d22d036f626948905341",
    ),
}
SEED = 42
CALIB_FRACTION = 0.10
DOWNLOAD_TIMEOUT_S = 60
MAX_DOWNLOAD_BYTES = 50 * 1024 * 1024


class ChecksumError(RuntimeError):
    """A downloaded file does not match its pinned SHA-256."""


class LeakageError(RuntimeError):
    """A test text also appears in train or calib."""


@dataclass(frozen=True)
class Row:
    id: str
    text: str
    label: str
    label_id: int


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(path: Path) -> str:
    return sha256_bytes(path.read_bytes())


def verify_checksum(data: bytes, expected: str, name: str) -> None:
    actual = sha256_bytes(data)
    if actual != expected:
        raise ChecksumError(f"{name}: sha256 {actual} does not match pinned {expected}")


def download(split: str) -> Path:
    """Fetch one raw parquet file at the pinned revision, verify it, and save it."""
    remote_path, expected = RAW_FILES[split]
    target = RAW_DIR / f"{split}.parquet"
    if target.exists() and sha256_file(target) == expected:
        return target
    url = f"https://huggingface.co/datasets/{DATASET}/resolve/{REVISION}/{remote_path}"
    # Fixed https URL built from constants; no user input reaches it.
    with urllib.request.urlopen(url, timeout=DOWNLOAD_TIMEOUT_S) as resp:  # noqa: S310
        data = resp.read(MAX_DOWNLOAD_BYTES + 1)
    if len(data) > MAX_DOWNLOAD_BYTES:
        raise ChecksumError(f"{split}.parquet is larger than {MAX_DOWNLOAD_BYTES} bytes")
    verify_checksum(data, expected, f"{split}.parquet")
    RAW_DIR.mkdir(parents=True, exist_ok=True)
    target.write_bytes(data)
    return target


def label_names(parquet_path: Path) -> list[str]:
    """Read the ordered intent names from the Hugging Face metadata in the parquet schema."""
    metadata = pq.read_schema(parquet_path).metadata or {}
    raw = metadata.get(b"huggingface")
    if raw is None:
        raise ValueError(f"{parquet_path.name}: no Hugging Face metadata with label names")
    names = json.loads(raw)["info"]["features"]["label"]["names"]
    if not isinstance(names, list) or not all(isinstance(n, str) for n in names):
        raise ValueError(f"{parquet_path.name}: label names are not a list of strings")
    return names


def read_rows(parquet_path: Path, split: str, names: Sequence[str]) -> list[Row]:
    table = pq.read_table(parquet_path, columns=["text", "label"]).to_pydict()
    rows = []
    for i, (text, raw_label) in enumerate(zip(table["text"], table["label"], strict=True)):
        label_id = int(raw_label)
        if not 0 <= label_id < len(names):
            raise ValueError(f"{split} row {i}: label id {label_id} out of range")
        rows.append(Row(id=f"{split}-{i:05d}", text=text, label=names[label_id], label_id=label_id))
    return rows


def stratified_split(
    rows: Sequence[Row], fraction: float, seed: int
) -> tuple[list[Row], list[Row]]:
    """Split rows into (keep, held_out), holding out `fraction` of every label, at least one.

    Deterministic for the same rows and seed. Both outputs keep the input order.
    """
    if not 0 < fraction < 1:
        raise ValueError("fraction must be between 0 and 1")
    by_label: dict[int, list[Row]] = defaultdict(list)
    for row in rows:
        by_label[row.label_id].append(row)
    rng = random.Random(seed)  # noqa: S311 - reproducible data split, not security
    held_ids: set[str] = set()
    for label_id in sorted(by_label):
        group = sorted(by_label[label_id], key=lambda r: r.id)
        rng.shuffle(group)
        n_held = max(1, round(len(group) * fraction))
        held_ids.update(r.id for r in group[:n_held])
    keep = [r for r in rows if r.id not in held_ids]
    held = [r for r in rows if r.id in held_ids]
    return keep, held


def write_jsonl(path: Path, rows: Iterable[Row]) -> None:
    lines = [
        json.dumps(
            {"id": r.id, "text": r.text, "label": r.label, "label_id": r.label_id},
            ensure_ascii=False,
        )
        for r in rows
    ]
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


def read_jsonl(path: Path) -> list[Row]:
    with path.open(encoding="utf-8") as f:
        return [Row(**json.loads(line)) for line in f if line.strip()]


def build_manifest(files: dict[str, Path], counts: dict[str, int], dropped: int = 0) -> dict:
    return {
        "dataset": DATASET,
        "revision": REVISION,
        "license": LICENSE,
        "seed": SEED,
        "calib_fraction": CALIB_FRACTION,
        "dropped_test_duplicates": dropped,
        "raw_sha256": {split: sha for split, (_, sha) in RAW_FILES.items()},
        "files": {
            name: {"path": path.name, "rows": counts[name], "sha256": sha256_file(path)}
            for name, path in sorted(files.items())
        },
    }


def fold(text: str) -> str:
    """Case and space folded text, for duplicate checks."""
    return " ".join(text.lower().split())


def shared_texts(a: Iterable[Row], b: Iterable[Row]) -> int:
    """Count distinct texts that appear in both row sets (case and space folded)."""
    return len({fold(r.text) for r in a} & {fold(r.text) for r in b})


def drop_test_duplicates(rows: Iterable[Row], test: Iterable[Row]) -> tuple[list[Row], int]:
    """Remove rows whose folded text also appears in test. Test itself is never changed."""
    rows = list(rows)
    test_texts = {fold(r.text) for r in test}
    kept = [r for r in rows if fold(r.text) not in test_texts]
    return kept, len(rows) - len(kept)


def check_no_leakage(train: Iterable[Row], calib: Iterable[Row], test: Iterable[Row]) -> None:
    """Raise LeakageError if any test text also appears in train or calib."""
    test = list(test)
    for name, rows in (("train", train), ("calib", calib)):
        overlap = shared_texts(rows, test)
        if overlap:
            raise LeakageError(f"{overlap} test texts also appear in {name}")


def main() -> int:
    train_raw = download("train")
    test_raw = download("test")
    names = label_names(train_raw)
    if label_names(test_raw) != names:
        raise ValueError("train and test label names differ")

    train_all = read_rows(train_raw, "train", names)
    test = read_rows(test_raw, "test", names)
    train_all, dropped = drop_test_duplicates(train_all, test)
    train, calib = stratified_split(train_all, CALIB_FRACTION, SEED)
    check_no_leakage(train, calib, test)

    SPLITS_DIR.mkdir(parents=True, exist_ok=True)
    files = {
        "train": SPLITS_DIR / "train.jsonl",
        "calib": SPLITS_DIR / "calib.jsonl",
        "test": SPLITS_DIR / "test.jsonl",
    }
    write_jsonl(files["train"], train)
    write_jsonl(files["calib"], calib)
    write_jsonl(files["test"], test)
    labels_path = SPLITS_DIR / "labels.json"
    labels_path.write_text(json.dumps(names, indent=2) + "\n", encoding="utf-8")

    counts = {"train": len(train), "calib": len(calib), "test": len(test), "labels": len(names)}
    manifest = build_manifest({**files, "labels": labels_path}, counts, dropped)
    (SPLITS_DIR / "MANIFEST.json").write_text(
        json.dumps(manifest, indent=2) + "\n", encoding="utf-8"
    )
    print(f"train={len(train)} calib={len(calib)} test={len(test)} labels={len(names)}")
    print(f"train rows dropped because their text is in test: {dropped}")
    print(f"texts shared by train and calib: {shared_texts(train, calib)}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
