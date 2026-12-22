import json
from collections import Counter
from pathlib import Path

import pytest

import prepare_data as pd
from prepare_data import Row


def make_rows(per_label: dict[int, int]) -> list[Row]:
    rows = []
    i = 0
    for label_id, n in per_label.items():
        for _ in range(n):
            rows.append(
                Row(id=f"t-{i:05d}", text=f"text {i}", label=f"l{label_id}", label_id=label_id)
            )
            i += 1
    return rows


def test_split_is_deterministic_for_same_seed() -> None:
    rows = make_rows({0: 50, 1: 30, 2: 20})
    assert pd.stratified_split(rows, 0.1, 42) == pd.stratified_split(rows, 0.1, 42)


def test_split_changes_with_seed() -> None:
    rows = make_rows({0: 50, 1: 30})
    assert pd.stratified_split(rows, 0.1, 42)[1] != pd.stratified_split(rows, 0.1, 7)[1]


def test_split_holds_out_fraction_of_every_label() -> None:
    rows = make_rows({0: 100, 1: 40, 2: 15})
    _, held = pd.stratified_split(rows, 0.1, 42)
    counts = Counter(r.label_id for r in held)
    assert counts == {0: 10, 1: 4, 2: 2}


def test_split_holds_out_at_least_one_per_label() -> None:
    rows = make_rows({0: 3, 1: 2})
    _, held = pd.stratified_split(rows, 0.1, 42)
    assert Counter(r.label_id for r in held) == {0: 1, 1: 1}


def test_split_has_no_overlap_and_no_loss() -> None:
    rows = make_rows({0: 37, 1: 23, 2: 11})
    keep, held = pd.stratified_split(rows, 0.1, 42)
    keep_ids, held_ids = {r.id for r in keep}, {r.id for r in held}
    assert keep_ids.isdisjoint(held_ids)
    assert keep_ids | held_ids == {r.id for r in rows}


def test_split_keeps_input_order() -> None:
    rows = make_rows({0: 20, 1: 20})
    keep, held = pd.stratified_split(rows, 0.2, 42)
    order = {r.id: i for i, r in enumerate(rows)}
    assert [order[r.id] for r in keep] == sorted(order[r.id] for r in keep)
    assert [order[r.id] for r in held] == sorted(order[r.id] for r in held)


@pytest.mark.parametrize("fraction", [0.0, 1.0, -0.1, 1.5])
def test_split_rejects_bad_fraction(fraction: float) -> None:
    with pytest.raises(ValueError, match="fraction"):
        pd.stratified_split(make_rows({0: 5}), fraction, 42)


def test_verify_checksum_accepts_match() -> None:
    data = b"banking77"
    pd.verify_checksum(data, pd.sha256_bytes(data), "x")


def test_verify_checksum_rejects_mismatch() -> None:
    with pytest.raises(pd.ChecksumError, match="does not match"):
        pd.verify_checksum(b"tampered", pd.sha256_bytes(b"original"), "x")


def test_jsonl_round_trip_keeps_unicode(tmp_path: Path) -> None:
    rows = [
        Row(id="a", text="मेरा कार्ड कहाँ है?", label="card_arrival", label_id=11),
        Row(id="b", text='quote " and \\ slash', label="age_limit", label_id=1),
    ]
    path = tmp_path / "rows.jsonl"
    pd.write_jsonl(path, rows)
    assert pd.read_jsonl(path) == rows
    assert "मेरा" in path.read_text(encoding="utf-8")


def test_build_manifest_records_rows_and_hashes(tmp_path: Path) -> None:
    f = tmp_path / "train.jsonl"
    f.write_text("{}\n", encoding="utf-8")
    manifest = pd.build_manifest({"train": f}, {"train": 1})
    assert manifest["revision"] == pd.REVISION
    assert manifest["seed"] == 42
    assert manifest["files"]["train"] == {
        "path": "train.jsonl",
        "rows": 1,
        "sha256": pd.sha256_file(f),
    }


def write_parquet(path: Path, texts: list[str], labels: list[int], names: list[str]) -> None:
    import pyarrow as pa
    import pyarrow.parquet as pq

    hf = {"info": {"features": {"label": {"names": names}}}}
    table = pa.table({"text": texts, "label": labels})
    table = table.replace_schema_metadata({b"huggingface": json.dumps(hf).encode()})
    pq.write_table(table, path)


def test_label_names_reads_hf_metadata(tmp_path: Path) -> None:
    path = tmp_path / "x.parquet"
    write_parquet(path, ["a"], [0], ["card_arrival", "age_limit"])
    assert pd.label_names(path) == ["card_arrival", "age_limit"]


def test_label_names_rejects_missing_metadata(tmp_path: Path) -> None:
    import pyarrow as pa
    import pyarrow.parquet as pq

    path = tmp_path / "x.parquet"
    pq.write_table(pa.table({"text": ["a"], "label": [0]}), path)
    with pytest.raises(ValueError, match="no Hugging Face metadata"):
        pd.label_names(path)


def test_label_names_rejects_non_string_names(tmp_path: Path) -> None:
    path = tmp_path / "x.parquet"
    write_parquet(path, ["a"], [0], [1, 2])  # type: ignore[list-item]
    with pytest.raises(ValueError, match="not a list of strings"):
        pd.label_names(path)


def test_read_rows_maps_ids_and_names(tmp_path: Path) -> None:
    path = tmp_path / "x.parquet"
    write_parquet(path, ["where is my card", "how old"], [1, 0], ["age_limit", "card_arrival"])
    rows = pd.read_rows(path, "test", ["age_limit", "card_arrival"])
    assert rows == [
        Row(id="test-00000", text="where is my card", label="card_arrival", label_id=1),
        Row(id="test-00001", text="how old", label="age_limit", label_id=0),
    ]


def test_read_rows_rejects_out_of_range_label(tmp_path: Path) -> None:
    path = tmp_path / "x.parquet"
    write_parquet(path, ["a"], [5], ["only"])
    with pytest.raises(ValueError, match="out of range"):
        pd.read_rows(path, "train", ["only"])


class FakeResponse:
    def __init__(self, data: bytes) -> None:
        self.data = data

    def read(self, size: int = -1) -> bytes:
        return self.data if size < 0 else self.data[:size]

    def __enter__(self) -> "FakeResponse":
        return self

    def __exit__(self, *exc: object) -> None:
        return None


def patch_download(monkeypatch: pytest.MonkeyPatch, tmp_path: Path, data: bytes) -> list[str]:
    urls: list[str] = []

    def fake_urlopen(url: str, timeout: int) -> FakeResponse:
        urls.append(url)
        return FakeResponse(data)

    monkeypatch.setattr(pd.urllib.request, "urlopen", fake_urlopen)
    monkeypatch.setattr(pd, "RAW_DIR", tmp_path / "raw")
    monkeypatch.setattr(pd, "RAW_FILES", {"train": ("data/train.parquet", pd.sha256_bytes(data))})
    return urls


def test_download_fetches_pinned_revision_and_saves(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    urls = patch_download(monkeypatch, tmp_path, b"parquet-bytes")
    path = pd.download("train")
    assert path.read_bytes() == b"parquet-bytes"
    assert urls == [
        f"https://huggingface.co/datasets/{pd.DATASET}/resolve/{pd.REVISION}/data/train.parquet"
    ]


def test_download_skips_network_when_file_is_valid(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    urls = patch_download(monkeypatch, tmp_path, b"parquet-bytes")
    pd.download("train")
    pd.download("train")
    assert len(urls) == 1


def test_download_rejects_tampered_file_and_writes_nothing(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    patch_download(monkeypatch, tmp_path, b"parquet-bytes")
    monkeypatch.setattr(pd, "RAW_FILES", {"train": ("data/train.parquet", "0" * 64)})
    with pytest.raises(pd.ChecksumError):
        pd.download("train")
    assert not (tmp_path / "raw" / "train.parquet").exists()


def row(i: int, text: str) -> Row:
    return Row(id=f"r-{i}", text=text, label="a", label_id=0)


def test_drop_test_duplicates_folds_case_and_space() -> None:
    train = [row(0, "Where is my CARD?"), row(1, "card  arrival   please"), row(2, "keep me")]
    test = [row(9, "where is my card?"), row(8, "Card arrival please")]
    kept, dropped = pd.drop_test_duplicates(train, test)
    assert [r.id for r in kept] == ["r-2"]
    assert dropped == 2


def test_drop_test_duplicates_keeps_everything_without_overlap() -> None:
    train = [row(0, "one"), row(1, "two")]
    kept, dropped = pd.drop_test_duplicates(train, [row(9, "three")])
    assert kept == train
    assert dropped == 0


@pytest.mark.parametrize("where", ["train", "calib"])
def test_check_no_leakage_rejects_a_shared_text(where: str) -> None:
    test = [row(9, "Lost my card")]
    leaked = [row(0, "lost  my CARD")]
    clean = [row(1, "other")]
    train, calib = (leaked, clean) if where == "train" else (clean, leaked)
    with pytest.raises(pd.LeakageError, match=where):
        pd.check_no_leakage(train, calib, test)
    pd.check_no_leakage(clean, clean, test)


def test_main_writes_splits_and_manifest(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    names = ["a", "b"]
    raw = {}
    for split, n in (("train", 40), ("test", 6)):
        path = tmp_path / f"{split}.parquet"
        texts = [f"{split} {i}" for i in range(n)]
        if split == "train":
            texts[0] = "TEST  0"  # the same text as test row 0, folded: must be dropped
        write_parquet(path, texts, [i % 2 for i in range(n)], names)
        raw[split] = path
    monkeypatch.setattr(pd, "download", lambda split: raw[split])
    monkeypatch.setattr(pd, "SPLITS_DIR", tmp_path / "splits")

    assert pd.main() == 0

    out = tmp_path / "splits"
    manifest = json.loads((out / "MANIFEST.json").read_text(encoding="utf-8"))
    assert {k: v["rows"] for k, v in manifest["files"].items()} == {
        "calib": 4,
        "labels": 2,
        "test": 6,
        "train": 35,
    }
    assert manifest["dropped_test_duplicates"] == 1
    test_rows = pd.read_jsonl(out / "test.jsonl")
    assert len(test_rows) == 6
    pd.check_no_leakage(
        pd.read_jsonl(out / "train.jsonl"), pd.read_jsonl(out / "calib.jsonl"), test_rows
    )
    for entry in manifest["files"].values():
        assert pd.sha256_file(out / entry["path"]) == entry["sha256"]
    kept_ids = {r.id for r in pd.read_jsonl(out / "train.jsonl")}
    kept_ids |= {r.id for r in pd.read_jsonl(out / "calib.jsonl")}
    assert "train-00000" not in kept_ids  # the duplicate of a test text


def test_main_writes_nothing_when_a_test_text_leaks(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    names = ["a", "b"]
    raw = {}
    for split, n in (("train", 40), ("test", 6)):
        path = tmp_path / f"{split}.parquet"
        texts = [f"{split} {i}" for i in range(n)]
        if split == "train":
            texts[0] = "test 0"
        write_parquet(path, texts, [i % 2 for i in range(n)], names)
        raw[split] = path
    monkeypatch.setattr(pd, "download", lambda split: raw[split])
    monkeypatch.setattr(pd, "SPLITS_DIR", tmp_path / "splits")
    monkeypatch.setattr(pd, "drop_test_duplicates", lambda rows, _test: (list(rows), 0))

    with pytest.raises(pd.LeakageError, match="test texts"):
        pd.main()
    assert not (tmp_path / "splits").exists()


def test_main_rejects_mismatched_label_names(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    write_parquet(tmp_path / "train.parquet", ["x"], [0], ["a"])
    write_parquet(tmp_path / "test.parquet", ["y"], [0], ["b"])
    monkeypatch.setattr(pd, "download", lambda split: tmp_path / f"{split}.parquet")
    with pytest.raises(ValueError, match="label names differ"):
        pd.main()


def test_download_rejects_oversized_body_and_writes_nothing(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    patch_download(monkeypatch, tmp_path, b"x" * 11)
    monkeypatch.setattr(pd, "MAX_DOWNLOAD_BYTES", 10)
    with pytest.raises(pd.ChecksumError, match="larger than"):
        pd.download("train")
    assert not (tmp_path / "raw" / "train.parquet").exists()


def test_shared_texts_counts_normalized_overlap() -> None:
    a = [
        Row(id="a1", text="Where is  my Card", label="x", label_id=0),
        Row(id="a2", text="unique", label="x", label_id=0),
    ]
    b = [
        Row(id="b1", text="where is my card", label="x", label_id=0),
        Row(id="b2", text="other", label="x", label_id=0),
    ]
    assert pd.shared_texts(a, b) == 1
    assert pd.shared_texts(a, []) == 0
