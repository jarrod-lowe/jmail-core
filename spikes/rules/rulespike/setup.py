"""The rules from rules/, an invented address book, and a core to try them in."""

from pathlib import Path

from rulespike import modules, notation
from rulespike.core import PLACES, SUMMARISERS, Core
from rulespike.types import TYPES

RULES = Path(__file__).parent.parent / "rules"
FILES = ("first", "yours", "last", "after", "orders-two-plugins")
ORDER_RULES = ("order-placed", "order-delivered", "orders")
CONTACTS = [
    {
        "id": "ct_shop",
        "addresses": ["@shop.example", "@shop-mail.example"],
        "labels": ["lb_orders"],
    },
    {
        "id": "ct_courier",
        "addresses": ["track@courier.example"],
        "labels": ["lb_orders", "lb_couriers"],
    },
    {"id": "ct_sister", "addresses": ["sister@family.example"], "labels": ["lb_family"]},
    {"id": "ct_power", "addresses": ["bills@power.example"], "labels": []},
    {"id": "ct_ci", "addresses": ["builds@ci.example"], "labels": []},
]
# One list, for threads and for people.
LABELS = (
    "lb_orders",
    "lb_couriers",
    "lb_family",
    "lb_builds",
    "lb_broken",
    "lb_shopping",
    "lb_reading",
    "lb_x",
    "lb_y",
)


def load(name):
    return notation.parse((RULES / f"{name}.txt").read_text())


# Every ID that a rule can name, by kind, for checking one when it is saved.
IDS = {
    "place": PLACES,
    "type": TYPES,
    "summariser": SUMMARISERS,
    "label": LABELS,
    "thread": ("new", "th_backups"),
    "rule": {rule["id"] for name in FILES for rule in load(name)},
}


def two_plugins():
    """Your rules, with the order rules swapped for the version with `order` and `courier`."""
    yours = load("yours")
    at = [r["id"] for r in yours].index(ORDER_RULES[0])
    rest = [r for r in yours if r["id"] not in ORDER_RULES]
    return rest[:at] + load("orders-two-plugins") + rest[at:]


# There a courier isn't a sender of orders, so it has only its own label.
TWO_LABELS = [
    c | {"labels": ["lb_couriers"]} if "lb_couriers" in c["labels"] else c for c in CONTACTS
]


def new_core(yours=None, contacts=CONTACTS, replace=(), off=()):
    """`replace` swaps modules for others of the same name, such as one that crashes. `off` turns
    off default rules."""
    chosen = {m["manifest"]["name"]: m for m in modules.BUILT_IN + modules.PLUGINS}
    chosen |= {m["manifest"]["name"]: m for m in replace}
    core = Core(
        chosen.values(),
        load("first"),
        load("yours") if yours is None else yours,
        load("last"),
        load("after"),
        contacts,
        LABELS,
        off,
    )
    core.new_thread("archive", "th_backups")  # the thread the user picked
    return core
