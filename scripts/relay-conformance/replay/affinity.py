"""Optional, preregistered placement inside a dedicated Linux test guest."""

from contextlib import contextmanager
import os
import platform

ISOLATED = "linux-8-isolated"


def cpu_partition(cpu, env=os.environ):
    mode = env.get("R14_CPU_PARTITION")
    if mode is None:
        return None
    if mode not in ("linux-8", ISOLATED) or cpu != 2 or platform.system() != "Linux":
        raise ValueError("eight-core partition requires Linux and a total gateway budget of two CPUs")
    if not set(range(8)) <= os.sched_getaffinity(0):
        raise ValueError("eight-core partition requires access to CPUs 0 through 7")
    return mode


def service_masks(mode, nodes):
    # Match the service PID order in cluster.launch and window.json.
    if mode not in ("linux-8", ISOLATED) or nodes not in (1, 2):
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

def gateway_groups(window, prior, seen, settings):
    """Validate independent node accounting, including persistent sessions."""
    if settings.get("cpu_partition") != ISOLATED:
        if "cgroups" in window:
            raise ValueError("unregistered gateway accounting")
        return
    if (
        settings.get("resource_boundary") != "cgroup v2 per gateway node"
        or settings.get("client_runtime_threads") != 2
        or settings.get("go_memory_mib") != 2048
    ):
        raise ValueError("incorrect isolated gateway budget")

    n = settings["nodes"]
    data = window["cgroups"]
    controller = data["controller"]
    if type(controller) is not int or controller <= 0 or any(len(data[k]) != n for k in ("before", "after")):
        raise ValueError("missing controller or gateway")
    if prior and prior["cgroups"]["controller"] != controller:
        raise ValueError("controller changed during replay")
    for index in range(n):
        pid = window["processes"][3 + index]
        before, after = data["before"][index], data["after"][index]
        ns, worker = before["namespace"], before["worker"]
        if ns in seen or ns == controller or worker in window["processes"]:
            raise ValueError("gateway shares accounting with another process")
        seen.add(ns)
        for snapshot in (before, after):
            if (
                any(type(snapshot[k]) is not int or snapshot[k] <= 0 for k in ("pid", "namespace", "worker"))
                or snapshot["namespace"] != ns
                or snapshot["pid"] != pid
                or snapshot["worker"] != worker
                or snapshot["members"] != sorted([pid, worker])
                or not all(type(member) is int for member in snapshot["members"])
                or any(type(snapshot[k]) is not int or snapshot[k] < 0 for k in (
                    "usage_us", "throttled", "rss_cache_bytes", "quota_us", "period_us",
                    "memory_bytes", "swap_bytes", "oom", "oom_kill",
                ))
                or snapshot["period_us"] != 100000
                or snapshot["quota_us"] != 200000 // n
                or snapshot["memory_bytes"] != 2**31 // n
                or snapshot["swap_bytes"] or snapshot["oom"] or snapshot["oom_kill"]
            ):
                raise ValueError("gateway resources or membership changed")
        earlier = prior["cgroups"]["after"][index] if prior else before
        if (
            earlier["namespace"] != ns or earlier["worker"] != worker
            or any(not earlier[k] <= before[k] <= after[k] for k in ("usage_us", "throttled"))
        ):
            raise ValueError("gateway accounting interrupted")
