"""Optional, preregistered placement inside a dedicated Linux test guest."""

from contextlib import contextmanager
import os
import platform


def cpu_partition(cpu, env=os.environ):
    mode = env.get("R14_CPU_PARTITION")
    if mode is None:
        return None
    if mode != "linux-8" or cpu != 2 or platform.system() != "Linux":
        raise ValueError("linux-8 requires Linux and a total gateway budget of two CPUs")
    if not set(range(8)) <= os.sched_getaffinity(0):
        raise ValueError("linux-8 requires access to CPUs 0 through 7")
    return mode


def service_masks(mode, nodes):
    # Match the service PID order in cluster.launch and window.json.
    if mode != "linux-8" or nodes not in (1, 2):
        raise ValueError("invalid CPU partition")
    gateways = [[4, 5]] if nodes == 1 else [[4], [5]]
    return [[2, 3], [2, 3], [0, 1], *gateways, [0, 1], [6, 7]]


@contextmanager
def child_placement(cpus):
    # On Linux the new process inherits the launching thread's mask.
    # Restore it before waiting for the child to become ready.
    if cpus is None:
        yield
        return
    original = os.sched_getaffinity(0)
    try:
        os.sched_setaffinity(0, cpus)
        yield
    finally:
        os.sched_setaffinity(0, original)


def sample(services):
    return [sorted(os.sched_getaffinity(p.proc.pid)) for p in services]
