"""CPU time per request of the installed hops and of the REST server it talks to, on the
benchmark tables.

    python client_cpu.py <benchmarks/feature_store> <seconds per case> <label>
"""
import json
import os
import pathlib
import random
import sys
import time

sys.path.insert(0, sys.argv[1])
seconds, label = float(sys.argv[2]), sys.argv[3]

import backend_rondb  # noqa: E402
import datagen  # noqa: E402

CUSTOMERS, ENTITIES = 100_000, 40
SERVER = int(pathlib.Path("/work/run/rdrs/pid").read_text())
TICK = os.sysconf("SC_CLK_TCK")


def server_cpu():
    fields = pathlib.Path(f"/proc/{SERVER}/stat").read_text().rsplit(")", 1)[1].split()
    return (int(fields[11]) + int(fields[12])) / TICK


backend = backend_rondb.Backend()
rng = random.Random(1)
columns = datagen.COLUMNS


def vectors(count, width):
    return lambda: backend.vectors(rng.sample(range(CUSTOMERS), count), columns[width])


cases = {
    "vector 64 columns": vectors(1, 64),
    "vector 4 columns": vectors(1, 4),
    "batch 100 x 4": vectors(100, 4),
    "batch 100 x 64": vectors(100, 64),
    "latest 100": lambda: backend.latest(rng.randrange(ENTITIES), 100),
    "aggregate 50": lambda: backend.aggregate(rng.randrange(ENTITIES), 50),
}
for name, call in cases.items():
    for _ in range(50):
        call()
    client = server = 1e9
    end = time.perf_counter() + seconds
    while time.perf_counter() < end:
        count, mine, theirs, started = 0, time.process_time(), server_cpu(), time.perf_counter()
        while time.perf_counter() - started < seconds / 4:
            call()
            count += 1
        client = min(client, (time.process_time() - mine) / count)
        server = min(server, (server_cpu() - theirs) / count)
    print(json.dumps({"client": label, "case": name, "client_us": round(client * 1e6, 1),
                      "server_us": round(server * 1e6, 1)}), flush=True)
