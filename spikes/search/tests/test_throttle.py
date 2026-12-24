from searchspike.throttle import TokenRateLimiter


class Clock:
    def __init__(self):
        self.t = 0.0
        self.slept = []

    def now(self):
        return self.t

    def sleep(self, s):
        self.slept.append(s)
        self.t += s


def test_no_wait_under_rate():
    c = Clock()
    lim = TokenRateLimiter(280_000, now=c.now, sleep=c.sleep)
    for _ in range(10):
        lim.acquire(10_000)
    assert c.slept == []


def test_waits_when_minute_budget_used():
    c = Clock()
    lim = TokenRateLimiter(60_000, now=c.now, sleep=c.sleep)
    lim.acquire(60_000)
    lim.acquire(30_000)
    assert sum(c.slept) >= 29.9


def test_long_run_rate_respected():
    c = Clock()
    lim = TokenRateLimiter(280_000, now=c.now, sleep=c.sleep)
    for _ in range(1000):
        lim.acquire(1500)
    tokens = 1000 * 1500
    assert c.t >= (tokens - 280_000) / 280_000 * 60 - 1


def test_oversized_request_still_proceeds():
    c = Clock()
    lim = TokenRateLimiter(1000, now=c.now, sleep=c.sleep)
    lim.acquire(5000)
    lim.acquire(1)
    assert c.t > 0


def test_threads_share_one_budget():
    from concurrent.futures import ThreadPoolExecutor

    c = Clock()
    lim = TokenRateLimiter(60_000, now=c.now, sleep=c.sleep)
    with ThreadPoolExecutor(4) as pool:
        list(pool.map(lambda _: lim.acquire(1_000), range(240)))
    assert lim.used == sum(n for _, n in lim.events) <= 60_000
    assert c.t >= 180  # four minutes' tokens: three waits
