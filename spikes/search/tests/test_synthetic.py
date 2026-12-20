import numpy as np

from searchspike.synthetic import perturbed_vectors


def test_perturbed_vectors_unit_norm_and_near_base():
    rng = np.random.default_rng(0)
    base = rng.normal(size=(50, 1024)).astype(np.float32)
    base /= np.linalg.norm(base, axis=1, keepdims=True)
    out = perturbed_vectors(base, 200, seed=3, sigma=0.02)
    assert out.shape == (200, 1024)
    assert np.allclose(np.linalg.norm(out, axis=1), 1, atol=1e-5)
    best = (out @ base.T).max(axis=1)
    assert best.min() > 0.3
    assert np.array_equal(out, perturbed_vectors(base, 200, seed=3, sigma=0.02))
