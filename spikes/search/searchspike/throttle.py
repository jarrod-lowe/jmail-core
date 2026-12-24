"""Keep embedding under the Titan V2 tokens-per-minute quota (sliding window)."""

from __future__ import annotations

import threading
import time
from collections import deque
from collections.abc import Callable


class TokenRateLimiter:
    def __init__(
        self,
        tokens_per_minute: int,
        now: Callable[[], float] = time.monotonic,
        sleep: Callable[[float], None] = time.sleep,
        window: float = 60.0,
    ) -> None:
        self.limit = tokens_per_minute
        self.now = now
        self.sleep = sleep
        self.window = window
        self.events: deque[tuple[float, int]] = deque()
        self.used = 0
        self._lock = threading.Lock()  # the deep step embeds from a few threads

    def _expire(self) -> None:
        cutoff = self.now() - self.window
        while self.events and self.events[0][0] <= cutoff:
            self.used -= self.events.popleft()[1]

    def acquire(self, tokens: int) -> None:
        with self._lock:  # held while it sleeps: every other caller must wait too
            while True:
                self._expire()
                if self.used + tokens <= self.limit or not self.events:
                    break
                wait = self.events[0][0] + self.window - self.now()
                self.sleep(max(wait, 0.01))
            self.events.append((self.now(), tokens))
            self.used += tokens
