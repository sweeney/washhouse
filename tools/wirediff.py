#!/usr/bin/env python3
"""Compare two washhouse outputs field by field.

  python3 tools/wirediff.py OLD NEW

OLD and NEW are washreplay output: -wire ("topic payload" lines) or -json
(one JSON object per line, keyed by its "type"). Messages are paired by
their order within each topic, flattened to key paths, and every path that
differs is counted, with list indexes folded (tanks[].ua_w_per_k), so a
change shows as the few fields it touched rather than a wall of lines.
Exits 0 when identical, 1 when not, 2 on bad usage. Python 3 stdlib only.
"""
import collections
import json
import re
import sys

_INDEX = re.compile(r"\[\d+\]")


def flatten(obj, path="", out=None):
    """obj as {key path: scalar}; an empty object or list is a value."""
    if out is None:
        out = {}
    if isinstance(obj, dict) and obj:
        for k, v in obj.items():
            flatten(v, "%s.%s" % (path, k) if path else k, out)
    elif isinstance(obj, list) and obj:
        for i, v in enumerate(obj):
            flatten(v, "%s[%d]" % (path, i), out)
    else:
        out[path] = obj
    return out


def messages(lines):
    """{topic or type: [payload, ...]} in the order read."""
    got = collections.defaultdict(list)
    for raw in lines:
        raw = raw.strip()
        if not raw:
            continue
        if raw.startswith("{"):
            obj = json.loads(raw)
            got[obj.get("type", "")].append(obj)
        else:
            topic, payload = raw.split(" ", 1)
            got[topic].append(json.loads(payload))
    return dict(got)


def compare(old, new):
    """(differing paths, message counts): {"topic:path": messages differing}
    and {topic: (old count, new count)} where the counts differ."""
    paths = collections.Counter()
    counts = {}
    for topic in sorted(set(old) | set(new)):
        a, b = old.get(topic, []), new.get(topic, [])
        if len(a) != len(b):
            counts[topic] = (len(a), len(b))
        for x, y in zip(a, b):
            fx, fy = flatten(x), flatten(y)
            seen = set()
            for p in set(fx) | set(fy):
                if fx.get(p, _MISSING) != fy.get(p, _MISSING):
                    seen.add("%s:%s" % (topic, _INDEX.sub("[]", p)))
            paths.update(seen)
    return dict(paths), counts


_MISSING = object()


def main(argv=None, opener=open, out=sys.stdout):
    argv = sys.argv[1:] if argv is None else argv
    if len(argv) != 2:
        sys.stderr.write("usage: wirediff.py OLD NEW\n")
        return 2
    with opener(argv[0]) as f:
        old = messages(f)
    with opener(argv[1]) as f:
        new = messages(f)
    paths, counts = compare(old, new)
    if not paths and not counts:
        out.write("identical\n")
        return 0
    for topic, (a, b) in sorted(counts.items()):
        out.write("%s: %d -> %d messages\n" % (topic, a, b))
    for p in sorted(paths):
        out.write("%s  %d\n" % (p, paths[p]))
    return 1


if __name__ == "__main__":
    sys.exit(main())
