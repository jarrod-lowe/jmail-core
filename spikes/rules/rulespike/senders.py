"""Which domains a contact can stand for."""

# Stands in for the Public Suffix List: whoever owns these gives names under them to others.
SHARED = {"example", "co.example", "hosting.example", "freemail.example"}


def domains(address):
    """The address's domain, then each one above it, stopping before a shared one."""
    domain = address.rpartition("@")[2]
    while domain and domain not in SHARED:
        yield domain
        domain = domain.partition(".")[2]


def can_be_a_contact(address):
    """Any one address, but not everybody at a shared domain, such as `@freemail.example`."""
    return not address.startswith("@") or any(domains(address))
