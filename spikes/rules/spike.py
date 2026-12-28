"""python spike.py demo|json|size"""

import ast
import sys
import textwrap

from rulespike import notation
from rulespike.setup import FILES, RULES, load
from rulespike.walks import all_walks

COLUMNS = (
    ("Mail", 23),
    ("Rules that acted", 38),
    ("Thread", 10),
    ("Place", 14),
    ("Labels", 14),
    ("To do", 25),
    ("Summary", 18),
    ("Notify", 6),
)
GROUPS = (
    ("first", "Default rules, first (you can turn any off)"),
    ("yours", "Yours"),
    ("last", "Default rules, last (you can turn any off)"),
)


def cells(row):
    done = f"({row['done']} done)" if row["done"] else ""
    return (
        row["what"],
        ", ".join(row["rules"]),
        row["thread"],
        f"{row['place']} {(row['day'] or '')[5:]}",
        ", ".join(row["labels"]),
        " ".join([*row["todo"], done]),
        row["summary"],
        "yes" if row["notify"] else "",
    )


def line(values):
    both = zip(values, COLUMNS, strict=True)
    return "  " + "  ".join(f"{value:<{width}}" for value, (_, width) in both).rstrip()


def demo():
    print("THE RULES, in order\n")
    for name, title in GROUPS:
        print(title)
        for rule in load(name):
            about = " ".join(rule["description"].split())
            print(
                textwrap.fill(about, 110, initial_indent=f"  {rule['name']}: ").replace(
                    "\n", "\n    "
                )
            )
    print("After everything (always run, and can't be turned off)")
    print(textwrap.indent(notation.show(load("after")), "  "))
    print("\nTHE MAIL")
    for walk in all_walks():
        print(f"\n{walk.title}")
        if walk.note:
            print(f"  {walk.note}")
        print(line([name for name, _ in COLUMNS]))
        print(line(["-" * width for _, width in COLUMNS]))
        for row in walk.rows:
            print(line(cells(row)))
            for entry in row["log"]:
                print(f"      ! {entry}")
            if row.get("reruns"):
                print("      ! an answer had changed, so the rules ran again")


def write_json():
    for name in FILES:
        (RULES / f"{name}.json").write_text(notation.to_json(load(name)))


def code_lines(path):
    """Lines that hold code: no blank lines, comments or docstrings."""
    text, skip = path.read_text(), set()
    for node in ast.walk(ast.parse(text)):
        if isinstance(node, ast.Expr) and isinstance(node.value, ast.Constant):
            skip |= set(range(node.lineno, node.end_lineno + 1))
    lines = enumerate(text.splitlines(), 1)
    return sum(bool(s.strip()) and s.strip()[0] != "#" and n not in skip for n, s in lines)


def size():
    for path in sorted((RULES.parent / "rulespike").glob("*.py")):
        print(f"{code_lines(path):5}  {path.name}")


if __name__ == "__main__":
    {"demo": demo, "json": write_json, "size": size}[sys.argv[1]]()
