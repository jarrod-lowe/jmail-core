"""Everything the script creates through the SDK carries Name, Application
and the jmail:spike tag teardown finds it by."""

import ast
from pathlib import Path

import pytest

from searchspike import aws
from searchspike.config import Config
from searchspike.paths import CONFIRM

PKG = Path(aws.__file__).resolve().parent


class RecordingS3V:
    def __init__(self):
        self.created = []

    def list_indexes(self, **kw):
        return {"indexes": []}

    def create_index(self, **kw):
        self.created.append(kw)


@pytest.mark.parametrize("name", [Config.index, *CONFIRM.values()])
def test_index_is_created_with_name_and_application(name):
    c = RecordingS3V()
    aws.S3VIndex(c, "vb", name).create()
    (call,) = c.created
    assert call["indexName"] == name
    assert call["tags"] == {"jmail:spike": "search", "Application": "jmail-spike", "Name": name}


def test_index_names_are_the_ones_the_spike_uses():
    assert {Config.index, *CONFIRM.values()} == {
        "spike-chunks",
        "spike-chunks-confirm-a",
        "spike-chunks-confirm-b",
    }


def creating_calls():
    """Every SDK call in the package whose name says it creates a resource."""
    for path in sorted(PKG.glob("*.py")):
        for node in ast.walk(ast.parse(path.read_text())):
            if (
                isinstance(node, ast.Call)
                and isinstance(node.func, ast.Attribute)
                and node.func.attr.startswith(("create_", "put_bucket_", "tag_"))
            ):
                yield path.name, node


def test_every_creating_call_passes_tags_built_from_the_name():
    calls = list(creating_calls())
    assert [(f, n.func.attr) for f, n in calls] == [("aws.py", "create_index")]
    for _, node in calls:
        (tags,) = [k.value for k in node.keywords if k.arg == "tags"]
        assert isinstance(tags, ast.Call) and ast.unparse(tags.func) == "tags"
