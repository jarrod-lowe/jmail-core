"""Hand-laid SVG diagrams for the architecture candidates page."""
from html import escape

CW, BW, BH, RH, X0, Y0 = 180, 120, 46, 85, 10, 20


def box_xy(c, r):
    return X0 + c * CW, Y0 + r * RH


def anchor(b, side, f=0.5):
    x, y = box_xy(b["c"], b["r"])
    return {
        "l": (x, y + BH * f),
        "r": (x + BW, y + BH * f),
        "t": (x + BW * f, y),
        "b": (x + BW * f, y + BH),
    }[side]


def svg(sid, label, boxes, arrows, width=860, height=None):
    rows = max(b["r"] for b in boxes.values())
    if height is None:
        height = int(Y0 + rows * RH + BH + 14)
    out = [
        f'<svg viewBox="0 0 {width} {height}" role="img" '
        f'aria-label="{escape(label)}">',
        "<defs>",
        f'<marker id="{sid}-k" viewBox="0 0 10 10" refX="9" refY="5" '
        'markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
        '<path d="M0,0L10,5L0,10z" fill="currentColor"/></marker>',
        f'<marker id="{sid}-a" viewBox="0 0 10 10" refX="9" refY="5" '
        'markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
        '<path d="M0,0L10,5L0,10z" class="accf"/></marker>',
        "</defs>",
    ]
    # arrows first so boxes sit on top of line ends
    labels = []
    for a in arrows:
        pts = a.get("pts")
        if pts is None:
            fb, fs, ff = a["f"]
            tb, ts, tf = a["t"]
            p1 = anchor(boxes[fb], fs, ff)
            p2 = anchor(boxes[tb], ts, tf)
            pts = [p1] + a.get("via", []) + [p2]
        cls = "ln"
        if a.get("acc"):
            cls += " acc"
        if a.get("dash"):
            cls += " dash"
        mk = f"{sid}-a" if a.get("acc") else f"{sid}-k"
        d = " ".join(f"{x:.0f},{y:.0f}" for x, y in pts)
        out.append(
            f'<polyline points="{d}" class="{cls}" '
            f'marker-end="url(#{mk})"/>'
        )
        if a.get("lab"):
            if "lp" in a:
                lx, ly = a["lp"]
            else:
                i = len(pts) // 2
                (x1, y1), (x2, y2) = pts[i - 1], pts[i]
                lx, ly = (x1 + x2) / 2, (y1 + y2) / 2 - 5
            anc = a.get("anc", "middle")
            lines = a["lab"].split("|")
            t = (
                f'<text x="{lx:.0f}" y="{ly:.0f}" class="lb" '
                f'text-anchor="{anc}">'
            )
            for j, ln in enumerate(lines):
                dy = 0 if j == 0 else 13
                t += f'<tspan x="{lx:.0f}" dy="{dy}">{escape(ln)}</tspan>'
            t += "</text>"
            labels.append(t)
    for b in boxes.values():
        x, y = box_xy(b["c"], b["r"])
        cls = "bx"
        if b.get("acc"):
            cls += " acc"
        if b.get("dash"):
            cls += " dash"
        out.append(
            f'<rect x="{x}" y="{y}" width="{BW}" height="{BH}" rx="3" '
            f'class="{cls}"/>'
        )
        l1, *rest = b["t"].split("|")
        tcls = "bt acct" if b.get("acc") else "bt"
        cx = x + BW / 2
        if rest:
            out.append(
                f'<text x="{cx:.0f}" y="{y + 19}" class="{tcls}" '
                f'text-anchor="middle">{escape(l1)}</text>'
            )
            out.append(
                f'<text x="{cx:.0f}" y="{y + 35}" class="bs" '
                f'text-anchor="middle">{escape(rest[0])}</text>'
            )
        else:
            out.append(
                f'<text x="{cx:.0f}" y="{y + 28}" class="{tcls}" '
                f'text-anchor="middle">{escape(l1)}</text>'
            )
    out += labels
    out.append("</svg>")
    return "\n".join(out)


def B(c, r, t, **kw):
    d = {"c": c, "r": r, "t": t}
    d.update(kw)
    return d


def backbone():
    bx = {
        "ses": B(0, 0, "ses-mail|EventBridge rule"),
        "rss": B(0, 1, "Scheduler|one per RSS feed"),
        "sqs": B(1, 0, "SQS FIFO intake|jmail-owned + DLQ"),
        "in": B(2, 0, "intake code|parse, thread, people"),
        "s3": B(3, 0, "S3 raw store|versions, Object Lock"),
        "br": B(4, 0, "Bedrock|Titan V2, Haiku 5.5"),
        "cog": B(2, 1, "Cognito + IAM|auth for callers"),
        "db": B(3, 1, "metadata store|+ change log"),
        "en": B(4, 1, "enrichment|stream or outbox"),
        "cl": B(1, 2, "clients|web, later mobile"),
        "api": B(3, 2, "API front|differs", acc=1, dash=1),
        "vec": B(4, 2, "S3 Vectors|index per account"),
        "push": B(2, 3, "push|differs", acc=1, dash=1),
    }
    ar = [
        dict(f=("ses", "r", .5), t=("sqs", "l", .5), lab="message"),
        dict(f=("rss", "r", .5), t=("sqs", "b", .5), lab="poll",
             lp=(168, 112)),
        dict(f=("sqs", "r", .5), t=("in", "l", .5), lab="per|account",
             lp=(340, 30)),
        dict(f=("in", "r", .35), t=("s3", "l", .35), lab="raw MIME",
             lp=(520, 30)),
        dict(f=("in", "r", .8), t=("db", "l", .3), lab="one|commit",
             lp=(536, 88), anc="end"),
        dict(f=("db", "r", .5), t=("en", "l", .5), lab="stream"),
        dict(f=("en", "t", .5), t=("br", "b", .5), lab="embed,|summarise",
             lp=(796, 84), anc="start"),
        dict(f=("en", "b", .5), t=("vec", "t", .5), lab="put vectors",
             lp=(796, 175), anc="start"),
        dict(f=("api", "t", .5), t=("db", "b", .5), lab="reads,|commits",
             lp=(616, 168), anc="start"),
        dict(f=("api", "r", .5), t=("vec", "l", .5), lab="query"),
        dict(f=("cog", "r", .5), t=("api", "l", .25), lab="auth",
             lp=(512, 182), anc="end"),
        dict(f=("cl", "r", .7), t=("api", "l", .7), lab="calls",
             lp=(430, 217)),
        dict(f=("db", "l", .85), t=("push", "r", .5),
             via=[(530, 144), (530, 298)], lab="nudge|after commit",
             lp=(538, 272), acc=1, dash=1, anc="start"),
        dict(f=("push", "l", .5), t=("cl", "b", .5), lab="state|changed",
             lp=(282, 266), dash=1, acc=1, anc="end"),
    ]
    return svg("bb", "Shared backbone: ses-mail and RSS feed an SQS FIFO "
               "queue; intake code writes raw mail to S3 and one commit to "
               "the metadata store; enrichment embeds and summarises into "
               "Bedrock and S3 Vectors; the API front and push path, which "
               "differ per candidate, serve clients.", bx, ar)


def cand_a():
    bx = {
        "as": B(1, 0, "λ api-assist|cookies, presign"),
        "se": B(2, 0, "Bedrock + S3 Vectors|search pipeline"),
        "ln": B(3, 0, "λ normalise,|thread-people"),
        "cl": B(0, 1, "client|GraphQL cache"),
        "gql": B(1, 1, "AppSync GraphQL|JS resolvers", acc=1),
        "db": B(2, 1, "DynamoDB|+ change items"),
        "sfn": B(3, 1, "Step Functions|Express intake"),
        "sqs": B(4, 1, "SQS intake|FIFO + DLQ"),
        "eb": B(2, 2, "EventBridge bus|domain events"),
    }
    ar = [
        dict(f=("cl", "r", .3), t=("gql", "l", .3), lab="GraphQL",
             lp=(160, 113)),
        dict(f=("gql", "l", .75), t=("cl", "r", .75), lab="nudge",
             lp=(160, 155), dash=1),
        dict(f=("gql", "r", .5), t=("db", "l", .5), lab="direct",
             acc=1, lp=(340, 123)),
        dict(f=("gql", "t", .5), t=("as", "b", .5), lab="signing only",
             lp=(256, 90), anc="start"),
        dict(f=("gql", "r", .15), t=("se", "l", .7), lab="search|(spike)",
             lp=(336, 66), anc="middle"),
        dict(f=("sqs", "l", .5), t=("sfn", "r", .5), lab="Pipe",
             lp=(700, 123)),
        dict(f=("sfn", "t", .5), t=("ln", "b", .5), lab="parse, thread",
             lp=(616, 90), anc="start"),
        dict(f=("sfn", "l", .5), t=("db", "r", .5), lab="transact",
             lp=(520, 123)),
        dict(f=("db", "b", .5), t=("eb", "t", .5), lab="Streams → Pipe",
             lp=(436, 175), anc="start"),
        dict(f=("eb", "l", .5), t=("gql", "b", .5), lab="IAM mutation",
             lp=(304, 196), anc="end"),
    ]
    return svg("ca", "Candidate A: the client calls AppSync GraphQL, whose "
               "JS resolvers read and write DynamoDB directly; Lambda only "
               "signs cookies and runs in intake; DynamoDB Streams flow "
               "through EventBridge back to AppSync as a subscription "
               "nudge.", bx, ar)


def cand_b():
    bx = {
        "s3": B(1, 0, "S3 files|immutable, cached"),
        "vec": B(4, 0, "S3 Vectors|hybrid search"),
        "cl": B(0, 1, "client|own store"),
        "cf": B(1, 1, "CloudFront|Free plan"),
        "hapi": B(2, 1, "HTTP API|JWT or IAM route"),
        "api": B(3, 1, "λ api (Go)|every request", acc=1),
        "db": B(4, 1, "DynamoDB|+ CHG items"),
        "evt": B(2, 2, "AppSync Events|channel per account"),
        "iw": B(4, 2, "λ intake-worker|from SQS"),
    }
    ar = [
        dict(f=("cl", "r", .5), t=("cf", "l", .5), lab="/v1 calls",
             lp=(160, 123)),
        dict(f=("cf", "t", .5), t=("s3", "b", .5), lab="signed cookies",
             lp=(256, 90), anc="start"),
        dict(f=("cf", "r", .5), t=("hapi", "l", .5), lab="route",
             lp=(340, 123)),
        dict(f=("hapi", "r", .5), t=("api", "l", .5), lab="invoke",
             acc=1, lp=(520, 123)),
        dict(f=("api", "r", .5), t=("db", "l", .5), lab="commit",
             lp=(700, 123)),
        dict(f=("api", "t", .7), t=("vec", "l", .5), lab="query",
             lp=(660, 50)),
        dict(f=("iw", "t", .5), t=("db", "b", .5), lab="commit",
             lp=(796, 175), anc="start"),
        dict(f=("api", "b", .5), t=("evt", "r", .3), lab="IAM publish",
             lp=(560, 190), anc="start"),
        dict(f=("iw", "l", .7), t=("evt", "r", .7), lab="IAM publish",
             lp=(610, 236)),
        dict(f=("evt", "l", .5), t=("cl", "b", .5), lab="WebSocket nudge",
             lp=(290, 222), dash=1, anc="middle"),
    ]
    return svg("cb", "Candidate B: the client calls a /v1 JSON API through "
               "CloudFront and an HTTP API to one Go Lambda on every "
               "request; the Lambda commits to DynamoDB and publishes a "
               "nudge to AppSync Events with IAM.", bx, ar)


def cand_c():
    bx = {
        "vec": B(2, 0, "S3 Vectors|hybrid search"),
        "cl": B(0, 1, "client|own store"),
        "hapi": B(1, 1, "HTTP API|JWT or IAM route"),
        "api": B(2, 1, "λ api (Go)|every request"),
        "dsql": B(3, 1, "Aurora DSQL|change_log, outbox", acc=1),
        "mt": B(4, 1, "λ maintenance|outbox sweep, purge"),
        "evt": B(1, 2, "AppSync Events|channel per user"),
        "in": B(3, 2, "λ intake|from SQS"),
    }
    ar = [
        dict(f=("cl", "r", .5), t=("hapi", "l", .5), lab="/v1 calls",
             lp=(160, 123)),
        dict(f=("hapi", "r", .5), t=("api", "l", .5), lab="invoke",
             lp=(340, 123)),
        dict(f=("api", "r", .5), t=("dsql", "l", .5), lab="TLS + IAM",
             acc=1, lp=(520, 123)),
        dict(f=("api", "t", .5), t=("vec", "b", .5), lab="query",
             lp=(436, 90), anc="start"),
        dict(f=("mt", "l", .5), t=("dsql", "r", .5), lab="chunked",
             lp=(700, 123)),
        dict(f=("in", "t", .5), t=("dsql", "b", .5), lab="one|transaction",
             lp=(616, 168), anc="start"),
        dict(f=("api", "b", .5), t=("evt", "r", .3), lab="publish",
             lp=(440, 172), anc="start"),
        dict(f=("in", "l", .7), t=("evt", "r", .7), lab="publish after commit",
             lp=(430, 236)),
        dict(f=("evt", "l", .5), t=("cl", "b", .5), lab="nudge",
             lp=(122, 196), dash=1, anc="end"),
    ]
    return svg("cc", "Candidate C: B's shape, with one Go Lambda on every "
               "request that connects to Aurora DSQL over TLS with an IAM "
               "token; intake commits one transaction; writers publish to "
               "AppSync Events after commit.", bx, ar)


def cand_d():
    bx = {
        "keys": B(0, 0, "keys table|per-message keys"),
        "api": B(1, 0, "λ api|commands, search"),
        "ev": B(2, 0, "events log|partition per account", acc=1),
        "in": B(3, 0, "λ intake|from SQS"),
        "cl": B(0, 1, "client|shared reducers"),
        "gql": B(1, 1, "AppSync GraphQL|JS resolvers"),
        "view": B(2, 1, "DynamoDB views|rebuildable"),
        "bus": B(3, 1, "EventBridge bus|via Streams, Pipe"),
        "pj": B(4, 1, "λ projector|FIFO per account"),
        "vec": B(4, 2, "S3 Vectors|search projection"),
    }
    ar = [
        dict(f=("keys", "r", .5), t=("api", "l", .5), lab="data keys",
             lp=(160, 37), dash=1),
        dict(f=("api", "r", .5), t=("ev", "l", .5), lab="append",
             acc=1, lp=(340, 37)),
        dict(f=("in", "l", .5), t=("ev", "r", .5), lab="append",
             acc=1, lp=(520, 37)),
        dict(f=("ev", "b", .5), t=("view", "t", .5), lab="inline views",
             lp=(436, 90), anc="start"),
        dict(f=("ev", "r", .9), t=("bus", "l", .4), lab="Streams",
             lp=(532, 84), anc="start"),
        dict(f=("bus", "r", .5), t=("pj", "l", .5), lab="FIFO",
             lp=(700, 123)),
        dict(f=("pj", "b", .5), t=("vec", "t", .5), lab="vectors",
             lp=(796, 175), anc="start"),
        dict(f=("gql", "t", .5), t=("api", "b", .5), lab="mutations,|search",
             lp=(256, 80), anc="start"),
        dict(f=("gql", "r", .5), t=("view", "l", .5), lab="direct reads",
             lp=(340, 123)),
        dict(f=("cl", "r", .3), t=("gql", "l", .3), lab="GraphQL",
             lp=(160, 113)),
        dict(f=("gql", "l", .75), t=("cl", "r", .75), lab="nudge",
             lp=(160, 155), dash=1),
        dict(pts=[(610, 151), (610, 172), (250, 172), (250, 151)],
             lab="IAM mutation", lp=(430, 188)),
    ]
    return svg("cd", "Candidate D: commands from AppSync go to one Lambda "
               "that appends to a per-account event log and updates inline "
               "views; AppSync reads views directly; Streams feed a "
               "projector for search and an IAM mutation that nudges "
               "clients.", bx, ar)
