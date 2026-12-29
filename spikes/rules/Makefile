# Rules spike. Run from spikes/rules/. Everything is offline, with invented mail.
SHELL := /bin/bash
UV := uv run --quiet

.PHONY: test lint fmt demo size

test:
	$(UV) pytest

lint:
	$(UV) ruff format --check .
	$(UV) ruff check .

fmt:
	$(UV) ruff format .
	$(UV) ruff check --fix .

## Every walk-through, as tables.
demo:
	@$(UV) python spike.py demo

## Lines of code in each file, without blank lines, comments and docstrings.
size:
	@$(UV) python spike.py size
