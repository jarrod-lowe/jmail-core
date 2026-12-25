"""A pretend AWS account: the old mail, the spike's bucket, and models that quote the
mail back. `trouble` makes one operation go wrong in a chosen way."""

import copy
import io

from boto3.dynamodb.types import TypeSerializer
from botocore.exceptions import ClientError

from summaryspike.rehearse import FakeBedrock

CANARY = "XCANARYX"
ACCOUNT = "111122223333"
KINDS = {
    "personal": "",
    "bulk": "List-Unsubscribe: <https://x.example>\n",
    "transactional": "Precedence: bulk\n",
}


def error(code="ValidationException", status=400):
    meta = {"HTTPStatusCode": status}
    body = {"Code": code, "Message": f"{CANARY} in the message"}
    return ClientError({"Error": body, "ResponseMetadata": meta}, "Op")


def mailbox():
    """150 single emails of each kind and 60 threads of 4, every part with a canary."""
    items, blobs = [], {}
    ser = TypeSerializer()
    sizes = [(1, k) for k in KINDS for _ in range(60)] + [(4, "personal")] * 50
    for t, (size, kind) in enumerate(sizes):
        for i in range(size):
            blob = f"{CANARY}-b{t}-{i}"
            item = {
                "pk": f"ACCOUNT#{CANARY}",
                "sk": f"EMAIL#{blob}",
                "blobId": blob,
                "receivedAt": f"2026-01-01T00:0{i}:00Z",
            }
            items.append({k: ser.serialize(v) for k, v in item.items()})
            what = "receipt" if kind == "transactional" else "note"
            language = "wir haben nicht und die der" if t % 5 == 0 else "the plan is for you"
            blobs[f"{CANARY}/{blob}"] = (
                f"From: {CANARY} Ann <{CANARY}@d{t}.example>\nTo: {CANARY}2@x.example\n"
                f"Subject: {what} {t} {CANARY}\nMessage-ID: <{blob}@x>\n{KINDS[kind]}"
                f"Date: Thu, 01 Jan 2026 00:0{i}:00 +0000\nReferences: <{CANARY}-b{t}-0@x>\n\n"
                f"{language} {i}. Please pay $5 to {CANARY} by 3 May.\n"
            ).encode()
    return items, blobs


class Body(io.BytesIO):
    pass


class Aws:
    """Stands in for cli.Aws. Every client is this object."""

    account = ACCOUNT
    bucket = f"jmail-spike-summary-{ACCOUNT}"
    mail_bucket = f"jmap-service-core-blobs-test-{ACCOUNT}"

    class exceptions:
        class NoSuchKey(Exception):
            pass

    def __init__(self, items, blobs, objects=None):
        self.items, self.blobs = items, blobs
        self.objects = objects if objects is not None else {}
        self.models = FakeBedrock()
        self.trouble = {}  # operation -> exception to raise, or function of the answer
        self.logging = None
        self.tags = {"Application": "jmail-spike"}
        self.exists = True
        self.seen = []

    def copy(self):
        return Aws(self.items, self.blobs, copy.copy(self.objects))

    def client(self, name):
        return self

    def _do(self, op, answer):
        self.seen.append(op)
        bad = self.trouble.get(op)
        if isinstance(bad, BaseException):
            raise bad
        out = answer()
        return bad(out) if bad else out

    # DynamoDB
    def scan(self, **kw):
        return self._do("scan", lambda: {"Items": self.items})

    def query(self, **kw):
        return self._do("query", lambda: {"Items": self.items})

    # S3
    def get_object(self, Bucket, Key, ExpectedBucketOwner, Range=""):
        assert ExpectedBucketOwner == ACCOUNT

        def answer():
            if Bucket == self.mail_bucket:
                return {"Body": Body(self.blobs[Key][: int(Range.split("-")[1]) + 1])}
            if Key not in self.objects:
                raise self.exceptions.NoSuchKey(f"{CANARY} {Key}")
            return {"Body": Body(self.objects[Key])}

        return self._do("get_object", answer)

    def put_object(self, Bucket, Key, Body, ExpectedBucketOwner):
        assert Bucket == self.bucket  # never the old mail's
        self._do("put_object", lambda: self.objects.__setitem__(Key, Body))

    def delete_object(self, Bucket, Key, ExpectedBucketOwner):
        assert Bucket == self.bucket
        self._do("delete_object", lambda: self.objects.pop(Key, None))

    def delete_objects(self, Bucket, Delete, ExpectedBucketOwner):
        assert Bucket == self.bucket
        for o in Delete["Objects"]:
            self.objects.pop(o["Key"])
        return self._do("delete_objects", dict)

    def delete_bucket(self, Bucket, ExpectedBucketOwner):
        assert Bucket == self.bucket and not self.objects
        self.exists = False

    def head_bucket(self, Bucket, ExpectedBucketOwner):
        if not self.exists:
            raise error("404", 404)
        return self._do("head_bucket", dict)

    def get_bucket_tagging(self, **kw):
        return {"TagSet": [{"Key": k, "Value": v} for k, v in self.tags.items()]}

    def get_public_access_block(self, **kw):
        return {"PublicAccessBlockConfiguration": {"BlockPublicAcls": True}}

    def get_bucket_encryption(self, **kw):
        return self._do("get_bucket_encryption", dict)

    def get_bucket_lifecycle_configuration(self, **kw):
        return {"Rules": [{"Expiration": {"Days": 30}}]}

    def get_paginator(self, op):
        aws = self

        class Pages:
            def paginate(self, Prefix="", **kw):
                keys = sorted(k for k in aws.objects if k.startswith(Prefix))
                found = {
                    "list_objects_v2": {"Contents": [{"Key": k} for k in keys]},
                    "list_object_versions": {
                        "Versions": [{"Key": k, "VersionId": "null"} for k in keys]
                    },
                    "get_resources": {
                        "ResourceTagMappingList": [{"ResourceARN": f"arn:aws:s3:::{aws.bucket}"}]
                    },
                }[op]
                return [aws._do(op, lambda: found)]

        return Pages()

    # Bedrock
    def get_model_invocation_logging_configuration(self):
        return self._do("logging", lambda: {"loggingConfig": self.logging} if self.logging else {})

    def get_foundation_model(self, modelIdentifier):
        return self._do(
            "get_model", lambda: {"modelDetails": {"modelLifecycle": {"status": "ACTIVE"}}}
        )

    def get_inference_profile(self, inferenceProfileIdentifier):
        return {"status": "ACTIVE"}

    def converse(self, **kw):
        return self._do("converse", lambda: self.models.converse(**kw))
