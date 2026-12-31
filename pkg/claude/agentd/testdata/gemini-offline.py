"""Restrict the Gemini fixture and its children to Unix sockets before exec."""
import ctypes as c
import errno
import os
import socket
import sys

lib = c.CDLL("libseccomp.so.2")
lib.seccomp_init.restype = c.c_void_p
ctx = c.c_void_p(lib.seccomp_init(0x7fff0000))  # SCMP_ACT_ALLOW
if not ctx:
    raise RuntimeError("seccomp_init failed")


class Comparison(c.Structure):
    _fields_ = [("arg", c.c_uint), ("op", c.c_int),
                ("a", c.c_uint64), ("b", c.c_uint64)]


# SCMP_CMP_NE on the socket domain. The TUI needs local IPC.
domain = Comparison(0, 1, socket.AF_UNIX, 0)
nr = lib.seccomp_syscall_resolve_name(b"socket")
if nr < 0 or lib.seccomp_rule_add_array(ctx, 0x50000 | errno.EPERM, nr, 1, c.byref(domain)):
    raise RuntimeError("cannot restrict sockets")
if lib.seccomp_load(ctx):
    raise RuntimeError("cannot apply seccomp")
for family in (socket.AF_INET, socket.AF_INET6):
    try:
        socket.socket(family)
    except PermissionError:
        continue
    raise RuntimeError("network still available")
os.execvp("node", ["node", *sys.argv[1:]])
