"""Check retained upstream bytes and Rain-local engine sources without touching GOMODCACHE."""

import argparse
import hashlib
import json
from pathlib import Path


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def local_purpose(name):
    if name.endswith("_test.go"):
        return "Rain-local native Vulkan, presentation, ABI or lifecycle regression test"
    if name.startswith("internal/graphicsdriver/vulkan/"):
        return "Rain native Windows amd64 Vulkan GPU driver, CGO disabled"
    if "vulkan_presenter" in name:
        return "Rain shared GPU texture transport to the premultiplied DirectComposition presenter"
    if name.startswith("internal/shaderir/spirv/") or name.startswith("cmd/kagespirv/"):
        return "Rain build-time Kage to SPIR-V compilation and uniform layout"
    if "vulkan" in name:
        return "Rain native Vulkan registration and Windows UI integration"
    raise ValueError("Unclassified local engine source: " + name)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--update", action="store_true", help="Update local hashes, preserving every recorded upstream hash")
    args = parser.parse_args()
    root = Path(__file__).resolve().parents[1] / "third_party" / "ebiten"
    manifest_path = root / "RAIN-UPSTREAM.json"
    original = manifest_path.read_bytes()
    newline = "\r\n" if b"\r\n" in original else "\n"
    manifest = json.loads(original)
    issues = []
    for name, entry in manifest["files"].items():
        path = root / name
        if not path.is_file():
            raise ValueError("Missing retained upstream source: " + name)
        current = digest(path)
        modified = current != entry["upstream_sha256"]
        if current != entry["retained_sha256"] or modified != entry["modified"]:
            issues.append("Stale retained hash: " + name)
        entry.update(retained_sha256=current, modified=modified)
    local = manifest.setdefault("local_files", {})
    excluded = {"RAIN-UPSTREAM.json", "RAIN-PATCH.md"}
    actual_local = {
        path.relative_to(root).as_posix()
        for path in root.rglob("*")
        if path.is_file() and path.relative_to(root).as_posix() not in manifest["files"]
        and path.relative_to(root).as_posix() not in excluded
    }
    for name in sorted(actual_local | set(local)):
        if name not in actual_local:
            raise ValueError("Missing recorded local source: " + name)
        current = digest(root / name)
        if name not in local:
            issues.append("Unrecorded local source: " + name)
            local[name] = {"sha256": current, "purpose": local_purpose(name)}
        elif local[name]["sha256"] != current:
            issues.append("Stale local hash: " + name)
            local[name]["sha256"] = current
    manifest["local_files"] = dict(sorted(local.items()))
    if args.update:
        manifest_path.write_bytes((json.dumps(manifest, indent=2) + "\n").replace("\n", newline).encode("utf-8"))
    elif issues:
        raise ValueError("\n".join(issues))
    print(json.dumps({"retained_files": len(manifest["files"]), "modified_retained_files": sum(e["modified"] for e in manifest["files"].values()), "local_files": len(local), "updated": bool(args.update), "issues": len(issues)}))


if __name__ == "__main__":
    main()
