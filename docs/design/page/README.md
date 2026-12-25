# Architecture candidates page

Generates the HTML version of `../ARCHITECTURE-CANDIDATES.md`.

```sh
pip install markdown
python3 build.py <output-dir>
```

`<output-dir>` must also hold `style.css` and `svg.py` (or be this folder).
The Markdown builder does not support nested lists.

**Out of date (2026-12-25):** the diagrams in `svg.py` and the cost bars in
`build.py` are drawn by hand, not read from the Markdown. They still show Haiku
5.5, a single hybrid search call and the old import costs. Update them before
publishing the page again.
