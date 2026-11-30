#!/usr/bin/env python3
"""Offline ModelTrace JSON worker; never accesses network, accounts, or secrets."""
from __future__ import annotations

import hashlib
import json
import math
from pathlib import Path
import re
import sys

ROOT = Path(__file__).resolve().parents[1]
UPSTREAM = ROOT / "upstream"
sys.path.insert(0, str(UPSTREAM))
import fingerprint

COMMIT = "d4131b30243dfa05e70180b5eedde742103f1d73"
BANK_PATH = UPSTREAM / "data/unified_bank.json"
BANK_SHA256 = hashlib.sha256(BANK_PATH.read_bytes()).hexdigest()
BANK = fingerprint.load_bank(BANK_PATH)
MODELS = tuple(item["id"] for item in BANK["models"])
MAX_INPUT = 1024 * 1024


def metadata() -> dict:
    return {"algorithm_commit": COMMIT, "bank_sha256": BANK_SHA256, "closed_set": True}


def score(request: dict) -> dict:
    result = {**metadata(), "status": "inconclusive", "reason": "", "expected_model": request.get("expected_model"), "used_outputs": 0}
    expected = request.get("expected_model")
    if expected not in MODELS:
        return {**result, "reason": "unknown_expected_model"}
    outputs = request.get("outputs")
    if not isinstance(outputs, list) or len(outputs) != 3:
        return {**result, "reason": "requires_three_complete_outputs"}
    diagnostics = []
    scoring_outputs = []
    ids = set()
    quality_warning = False
    for index, output in enumerate(outputs):
        if not isinstance(output, dict):
            return {**result, "reason": "invalid_output_record"}
        identity = output.get("challenge_id")
        count = output.get("expected_count")
        text = output.get("text")
        if not isinstance(identity, str) or not identity or identity in ids or not isinstance(count, int) or isinstance(count, bool) or not 292 <= count <= 332:
            return {**result, "reason": "invalid_challenge_metadata"}
        ids.add(identity)
        if output.get("complete") is not True or output.get("error"):
            return {**result, "reason": "probe_error_or_incomplete"}
        if not isinstance(text, str) or len(text.encode("utf-8")) > 128 * 1024:
            return {**result, "reason": "invalid_output_text"}
        # Preserve the upstream challenge's comma/space/newline formats, but
        # never extract a partial run from mixed prose or a truncated answer.
        sequence = text.strip()
        if sequence.startswith("```"):
            fence = re.fullmatch(r"```(?:json)?\s*\n?(.*?)\n?```", sequence, re.DOTALL | re.IGNORECASE)
            if not fence:
                return {**result, "reason": "invalid_numeric_syntax"}
            sequence = fence.group(1).strip()
        if sequence.startswith("[") and sequence.endswith("]"):
            sequence = sequence[1:-1].strip()
        if not re.fullmatch(r"[0-9]+(?:[\s,，、;；]+[0-9]+)*", sequence):
            return {**result, "reason": "invalid_numeric_syntax"}
        received = [int(value) for value in re.findall(r"[0-9]+", sequence)]
        # The upstream scorer filters out-of-range values and accepts sufficient
        # samples, rather than requiring perfect counting. Preserve that ranking
        # without treating imperfect output as actionable mismatch evidence.
        tokens = fingerprint.parse_numbers(sequence)
        minimum = max(80, math.ceil(count * 0.55))
        discarded = len(received) - len(tokens)
        warnings = []
        if discarded:
            warnings.append("out_of_range_numbers")
        if len(received) != count:
            warnings.append("numeric_count_mismatch")
        quality_warning = quality_warning or bool(warnings)
        diagnostics.append({
            "index": index, "challenge_id": identity,
            "received_numbers": len(received), "parsed_numbers": len(tokens),
            "expected_numbers": count, "minimum_numbers": minimum,
            "discarded_out_of_range": discarded,
            "count_difference": len(received) - count,
            "warnings": warnings, "accepted": len(tokens) >= minimum,
        })
        if len(tokens) < minimum:
            return {**result, "reason": "insufficient_valid_numbers", "diagnostics": diagnostics}
        # Pass the original response to the unchanged upstream scorer. No
        # sorting, value replacement, padding or repair of a sample is allowed.
        scoring_outputs.append({"text": text, "expected_count": count})
    scored = fingerprint.analyze_global_outputs(scoring_outputs, BANK)
    rows = scored["results"]
    probability = float(rows[0]["probability"])
    margin = probability - float(rows[1]["probability"])
    min_probability = request.get("min_probability", 0)
    min_margin = request.get("min_margin", 0)
    for threshold in (min_probability, min_margin):
        if not isinstance(threshold, (int, float)) or isinstance(threshold, bool) or not math.isfinite(threshold) or not 0 <= threshold <= 1:
            return {**result, "reason": "invalid_threshold"}
    result.update({
        "used_outputs": scored["used_outputs"],
        "attributed_model": scored["prediction"],
        "probability": probability,
        "margin": margin,
        "expected_probability": next(row["probability"] for row in rows if row["model"] == expected),
        "diagnostics": diagnostics,
        "results": [{"model": row["model"], "probability": row["probability"]} for row in rows],
        "calibration": scored["calibration"],
    })
    if quality_warning:
        return {**result, "reason": "sample_quality_deviation"}
    if probability < min_probability or margin < min_margin:
        return {**result, "reason": "below_configured_threshold"}
    return {**result, "status": "consistent" if scored["prediction"] == expected else "mismatch", "reason": "closed_set_top1_comparison"}


def handle(request: dict) -> dict:
    if not isinstance(request, dict):
        raise ValueError("request must be an object")
    if request.get("op") == "challenges":
        return {**metadata(), "challenges": fingerprint.generate_challenges(3), "supported_models": MODELS}
    if request.get("op") == "models":
        return {**metadata(), "supported_models": MODELS}
    if request.get("op") == "score":
        return score(request)
    raise ValueError("unsupported operation")


def main() -> None:
    raw = sys.stdin.buffer.read(MAX_INPUT + 1)
    try:
        if len(raw) > MAX_INPUT:
            raise ValueError("request too large")
        result = handle(json.loads(raw))
    except Exception:
        # Never include prompts, response text, file paths or arbitrary exceptions.
        result = {**metadata(), "status": "inconclusive", "reason": "worker_input_or_scoring_error"}
    print(json.dumps(result, ensure_ascii=False, allow_nan=False, separators=(",", ":")))


if __name__ == "__main__":
    main()
