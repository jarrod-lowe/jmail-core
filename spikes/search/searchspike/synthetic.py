"""Synthetic vectors for Enron filler: perturbed copies of real ones."""

from __future__ import annotations

import numpy as np


def perturbed_vectors(base: np.ndarray, n: int, seed: int, sigma: float = 0.02) -> np.ndarray:
    rng = np.random.default_rng(seed)
    picks = base[rng.integers(0, len(base), size=n)]
    out = picks + rng.normal(0, sigma, size=picks.shape)
    out /= np.linalg.norm(out, axis=1, keepdims=True)
    return out.astype(np.float32)
