import re
import sys
import urllib.parse

import markdown

sys.path.insert(0, sys.argv[1])
import svg  # noqa: E402

import os
MD = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "ARCHITECTURE-CANDIDATES.md")
OUT = sys.argv[1] + "/index.html"
src = open(MD).read()

# Split into the intro and the h2 sections.
parts = re.split(r"(?m)^## ", src)
intro_md = parts[0]
secs = ["## " + p for p in parts[1:]]
ids = ["decide", "matrix", "backbone", "a", "b", "c", "d", "hybrids",
       "ruled-out", "spikes", "sources"]
assert len(secs) == len(ids), len(secs)
nav = [("decide", "Decision"), ("matrix", "Matrix"),
       ("costs", "Costs"), ("backbone", "Backbone"), ("a", "A"),
       ("b", "B"), ("c", "C"), ("d", "D"), ("hybrids", "Hybrids"),
       ("ruled-out", "Ruled out"), ("spikes", "Spikes"),
       ("sources", "Sources")]

md = markdown.Markdown(extensions=["tables", "fenced_code", "toc"])


def conv(t):
    md.reset()
    return md.convert(t)


MARK = {
    "✅": '<span class="m g"><span class="vh">good</span></span>',
    "⚠️": '<span class="m c"><span class="vh">caveats</span></span>',
    "❌": '<span class="m w"><span class="vh">weak</span></span>',
}


def marks(h):
    for k, v in MARK.items():
        h = h.replace(k, v)
    return h


def wrap_tables(h, cls=""):
    return re.sub(
        r"<table>(.*?)</table>",
        lambda m: f'<div class="scroll"><table class="{cls}">'
        f"{m.group(1)}</table></div>",
        h, flags=re.S)


figs = iter([
    (svg.backbone(), "The parts in brick, the API front and the push "
     "path, are where the candidates differ. Everything else is shared. "
     "Clients fetch files from S3 through CloudFront signed cookies."),
    (svg.cand_a(), "A puts no Lambda on reads: AppSync resolvers reach "
     "DynamoDB directly, and push needs no code."),
    (svg.cand_b(), "B runs its own Go Lambda on every request, which is "
     "what makes it testable and also what exposes it to cold starts."),
    (svg.cand_c(), "C keeps B's request path and swaps the store for Aurora "
     "DSQL, adding a database connect to every cold start."),
    (svg.cand_d(), "D makes the event log the source of truth; every view, "
     "including search, is built from it."),
])


def mermaid_to_svg(h):
    def rep(_m):
        s, cap = next(figs)
        return (f'<figure><div class="scroll fig">{s}</div>'
                f"<figcaption>{cap}</figcaption></figure>")
    return re.sub(r'<pre><code class="language-mermaid">.*?</code></pre>',
                  rep, h, flags=re.S)


# ---- intro: title + lede
intro_lines = intro_md.strip().splitlines()
lede = conv("\n".join(intro_lines[2:])).replace('<a href="CONCEPT.md">CONCEPT.md</a>', "the concept document (<code>CONCEPT.md</code>)")

# ---- decide section: pull out the at-a-glance table
dec = secs[0]
tbl = re.search(r"(?ms)^\| \|.*?\n\n", dec).group(0)
dec_rest = dec.replace(tbl, "")
glance_rows = [r for r in tbl.strip().splitlines()[2:]]
glance = ['<dl class="glance">']
for r in glance_rows:
    cells = [c.strip() for c in r.strip("|").split("|")]
    letter, name, line = cells
    body = conv(line)[3:-4]
    glance.append(f'<div><dt><b>{letter}</b> {name}</dt><dd>{body}</dd></div>')
glance.append("</dl>")
glance = "\n".join(glance)
dec_html = conv(dec_rest)
dec_html = dec_html.replace(
    'href="#hard-delete-means-unreadable-everywhere-within-7-days"',
    'href="#hard-delete"')

# ---- matrix section: split matrix and cost bars
mx = secs[1]
cost_head = re.search(r"(?m)^### (.*)$", mx).group(1)
mx_main, mx_cost = mx.split("### " + cost_head)
mx_html = conv(mx_main)
mx_html = re.sub(r"<table>(.*?)</table>",
                 lambda m: '<div class="scroll"><table class="stack matrix">'
                 + m.group(1) + "</table></div>", mx_html, flags=re.S)
mx_html = re.sub(r"<tr>\n<td>", '<tr>\n<td class="rh" data-l="">', mx_html)
mx_html = mx_html.replace("Ratings: ✅ good, ⚠️ acceptable with caveats, ❌ weak. ", "")
legend = ('<p class="legend"><span class="m g"></span>good '
          '<span class="m c"></span>acceptable with caveats '
          '<span class="m w"></span>weak</p>')
mx_html = mx_html.replace("<p>\"(fixed)\"", legend + "<p>\"(fixed)\"", 1)
mx_html = marks(mx_html)

# cost bars as HTML rows
cost = {
    "Idle / month": (25, {"A": (14, 16), "B": (14, 16), "C": (21, 21),
                          "D": (14, 16)}, "{}"),
    "Normal month, infrastructure, excl. AI": (35, {
        "A": (24, 28), "B": (21, 25), "C": (24, 30), "D": (22, 26)}, "{}"),
    "Gmail import per account, lazy summaries": (75, {
        "A": (35, 60), "B": (35, 60), "C": (36, 62), "D": (35, 60)}, "{}"),
}
cb = ['<div class="bars">']
for title, (mx_v, vals, _f) in cost.items():
    cb.append(f'<div class="bargroup"><h3>{title}</h3>')
    for k, (lo, hi) in vals.items():
        lab = f"~${lo}" if lo == hi else f"~${lo}–{hi}"
        acc = " hot" if k == "C" else ""
        cb.append(
            f'<div class="bar{acc}"><span class="bk">{k}</span>'
            f'<span class="tr"><span class="lo" style="width:{lo / mx_v * 100:.1f}%"></span>'
            f'<span class="hi" style="width:{(hi - lo) / mx_v * 100:.1f}%"></span></span>'
            f'<span class="bv">{lab}</span></div>')
    cb.append("</div>")
cb.append("</div>")
cost_md = mx_cost.strip().splitlines()
# keep the normalisation line and the bullets; drop the text-bar table
norm = []
rest = []
in_tbl = False
for ln in cost_md:
    if ln.startswith("|"):
        in_tbl = True
        continue
    (rest if in_tbl else norm).append(ln)
cost_html = (
    f'<section id="costs" class="sub"><h3 class="h3big">{cost_head}</h3>'
    + conv("\n".join(norm)).replace("<p>", '<p class="norm">', 1)
    + "\n".join(cb) + conv("\n".join(rest)) + "</section>")

# ---- remaining sections
body = []
for sid, s in zip(ids[2:], secs[2:]):
    h = conv(s)
    h = mermaid_to_svg(h)
    h = wrap_tables(h)
    h = marks(h)
    h = h.replace('id="hard-delete-means-unreadable-everywhere-within-7-days"',
                  'id="hard-delete"')
    h = h.replace('href="#two-hybrids-are-worth-keeping-in-view"',
                  'href="#hybrids"')
    body.append(f'<section id="{sid}" class="band">{h}</section>')

css = open(sys.argv[1] + "/style.css").read()
navh = "".join(f'<a href="#{i}">{t}</a>' for i, t in nav)

html = f"""<!DOCTYPE html>
<html lang="en-AU">
<head>
<meta charset="utf-8">
<title>Architecture candidates</title>
<meta name="claude:search" content="A comparison of four general AWS architecture options for jmail-core, a personal universal inbox: AppSync-first, own HTTP protocol, Aurora DSQL relational core and event-sourced. It opens with the recommendation and a ruled comparison matrix with cost bars, then a shared backbone diagram, one section per candidate with diagrams, ruled-out services, spikes and sources. Also called an architecture options comparison or architecture decision record. Planning-office look in stone, black and brick.">
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="preconnect" href="https://fonts.googleapis.com">
<link rel="preconnect" href="https://fonts.gstatic.com" crossorigin>
<link href="https://fonts.googleapis.com/css2?family=Schibsted+Grotesk:wght@400;500;700&display=swap" rel="stylesheet">
<style>
{css}
</style>
</head>
<body>
<header class="band top">
<h1>Architecture candidates</h1>
<div class="lede">{lede}</div>
{glance}
</header>
<div class="navbar"><nav class="scroll links" aria-label="Sections">{navh}</nav></div>
<main>
<div class="band lead">
<div class="leadgrid">
<section id="matrix" class="mx">{mx_html}</section>
<aside id="decide" class="verdict">{dec_html}</aside>
</div>
{cost_html}
</div>
{''.join(body)}
</main>
<footer class="band foot"><p>Markdown copy in the repository at <code>docs/design/ARCHITECTURE-CANDIDATES.md</code>. Requirements in <code>docs/design/CONCEPT.md</code>.</p></footer>
<script>
{{for(const c of document.querySelectorAll('.stack td:not([data-l])')){{let i=0,p=c;while(p=p.previousElementSibling)i+=p.colSpan;c.dataset.l=c.closest('table').rows[0].cells[i]?.textContent||''}}}}
</script>
</body>
</html>
"""
# The page is viewed away from the repository, so relative document links
# point at the files on GitHub, resolved against the Markdown's folder.
REPO_DOCS = "https://github.com/jarrod-lowe/jmail-core/blob/main/docs/design/"


def rebase(m):
    return 'href="' + urllib.parse.urljoin(REPO_DOCS, m.group(1)) + '"'


html = re.sub(r'href="(?!#|[a-z][a-z0-9+.-]*:|//)([^"]+)"', rebase, html)

open(OUT, "w").write(html)
print("ok", len(html))
