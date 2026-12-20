"""Map stable behavior IDs to declarations in this checkout, independent of release names."""
import json
from pathlib import Path
import re

MARK = re.compile(r"^// gate:(file|function|test) ([a-z0-9-]+)$", re.M)
DECL = re.compile(r"\nfunc (?:\([^()\n]+\) )?(\w+)[(\[]")

def discover(files):
    found = {}
    for path, source in files:
        for mark in MARK.finditer(source):
            category, label = mark.groups()
            key = category, label
            if key in found:
                raise ValueError(f"duplicate gate {label}")
            name = None
            if category != "file":
                decl = DECL.match(source, mark.end())
                if not decl or (category == "test") != path.endswith("_test.go"):
                    raise ValueError(f"{path}: misplaced gate {label}")
                name = decl[1]
            found[key] = path, name
    return found


def resolve(root):
    manifest = json.loads((root / ".verify/gates.json").read_text())
    lookup = discover((p.relative_to(root).as_posix(), p.read_text())
                      for p in (root / "internal").rglob("*.go"))
    expected = {(group, k) for group in ("file", "test", "function") for k in manifest[group]}
    if any(len(group) != len(set(group)) for group in manifest.values()):
        raise ValueError("duplicate manifest gate")
    if set(lookup) != expected or not all(manifest.values()):
        raise ValueError(f"gate IDs differ: {set(lookup) ^ expected}")
    files = set()
    functions = {}
    tests = {}
    for (group, label), (path, name) in lookup.items():
        if group == "file":
            files.add(path)
        elif group == "function":
            functions.setdefault(path, []).append(name)
        else:
            config = manifest[group][label]
            qualified = str(Path(path).parent) + "/" + name
            tests[qualified] = config
    return files, functions, tests
