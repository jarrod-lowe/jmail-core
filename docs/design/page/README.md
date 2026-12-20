# Architecture candidates page

Generates the HTML version of `../ARCHITECTURE-CANDIDATES.md`.

```sh
pip install markdown
python3 build.py <output-dir>
```

`<output-dir>` must also hold `style.css` and `svg.py` (or be this folder).
The Markdown builder does not support nested lists.
