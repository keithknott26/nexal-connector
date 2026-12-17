"""Explicitly experimental trusted-LAN scalar smoke test, NOT model sharding."""

import ipaddress
import json
import os
import threading
import importlib

from .runtime import config_from_file, verify_dependencies
from .security import SHA256, Rejected, absolute_local, digest, integer, read_regular

RFC1918 = tuple(ipaddress.ip_network(value) for value in (
    "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
))


def validate_hostfile(path: str, expected_digest: str, rank: int) -> list:
    # Checked before the file is read, as verify_model checks its manifest pin:
    # an uppercase, truncated or non-string pin can never equal a hexdigest, so
    # comparing it would misreport a mistyped --hostfile-sha256 as a hostfile
    # that "changed" and send the operator looking at the wrong file.
    if not isinstance(expected_digest, str) or not SHA256.fullmatch(expected_digest):
        raise Rejected("a pinned ring hostfile SHA-256 is required")
    data = read_regular(absolute_local(path), 64 * 1024, private=True)
    if digest(data) != expected_digest:
        raise Rejected("ring hostfile changed")
    try:
        # Decoded as UTF-8 and nothing else, as strict_json does. Handed bytes,
        # json.loads guesses the encoding and also reads UTF-16, UTF-32 and a
        # UTF-8 byte order mark; the Go planner only ever writes UTF-8, so a
        # hostfile in any other encoding is not one it produced. A mark that
        # survives decoding is refused by the parser as a ValueError.
        hosts = json.loads(data.decode("utf-8"))
    except (ValueError, UnicodeError, RecursionError) as error:
        # RecursionError: a hostfile that is mostly "[" exhausts the parser's
        # stack, and that is not a ValueError.
        raise Rejected("invalid ring hostfile") from error
    if not isinstance(hosts, list) or not 2 <= len(hosts) <= 8:
        raise Rejected("experimental ring requires 2–8 explicitly approved LAN peers")
    integer(rank, 0, len(hosts) - 1)
    seen = set()
    for entry in hosts:
        if not isinstance(entry, list) or len(entry) != 1 or not isinstance(entry[0], str):
            raise Rejected("one explicit numeric IPv4 endpoint per rank required")
        address, separator, port = entry[0].rpartition(":")
        try:
            ip = ipaddress.IPv4Address(address)
            number = int(port)
        except ValueError as error:
            raise Rejected("invalid peer address") from error
        if not separator or not any(ip in network for network in RFC1918):
            raise Rejected("only explicit RFC1918 LAN addresses are approved")
        # str(number) == port refuses a zero-padded port such as "05100": int()
        # reads it as 5100, but the Go planner writes ports with
        # netip.AddrPort.String(), which never pads, so such a hostfile is not
        # one it produced (the same reasoning that refuses a zero-padded octet).
        if (not port.isascii() or not port.isdecimal() or port != str(number)
                or not 1024 <= number <= 65535):
            raise Rejected("nonprivileged numeric peer port required")
        if address in seen:
            raise Rejected("each rank must use a distinct approved peer address")
        seen.add(address)
    return hosts


def smoke(config_path: str, hostfile: str, hostfile_sha256: str, rank: int,
          *, experimental_trusted_lan: bool = False) -> dict:
    if experimental_trusted_lan is not True:
        raise Rejected("explicit experimental trusted-LAN opt-in is required")
    hosts = validate_hostfile(hostfile, hostfile_sha256, rank)
    verify_dependencies(config_from_file(config_path))
    # Avoid Python signal handlers depending on a blocked C extension returning.
    # This fixed smoke process self-terminates; the Go owner should also use
    # a process-group deadline and cancel every rank on any failure.
    finished = threading.Event()

    def deadline():
        if not finished.wait(30):
            os._exit(124)

    threading.Thread(target=deadline, daemon=True).start()
    try:
        os.environ["MLX_RANK"] = str(rank)
        os.environ["MLX_HOSTFILE"] = str(absolute_local(hostfile))
        mx = importlib.import_module("mlx.core")
        world = mx.distributed.init(strict=True, backend="ring")
        if world.size() != len(hosts) or world.rank() != rank:
            raise Rejected("ring rank membership mismatch")
        value = mx.distributed.all_sum(mx.array([rank + 1], dtype=mx.int32), group=world)
        mx.eval(value)
        observed = int(value.item())
        expected = len(hosts) * (len(hosts) + 1) // 2
        if observed != expected:
            raise Rejected("ring collective returned an unexpected result")
        return {"schema_version": 1, "experimental": True, "backend": "ring",
                "rank": rank, "world_size": len(hosts), "sum": observed,
                "distributed_inference_enabled": False}
    finally:
        finished.set()
