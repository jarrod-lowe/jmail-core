"""Run a command of the summary model spike: `python spike.py <command>`."""

import sys
from pathlib import Path

sys.path.append(str(Path(__file__).resolve().parent.parent / "search"))  # searchspike

from summaryspike.cli import main

if __name__ == "__main__":
    sys.exit(main())
