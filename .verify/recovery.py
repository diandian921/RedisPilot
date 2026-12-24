"""Verify recovery using isolated state and the current and previous Mac builds."""
from release_version import VERSION
import hashlib
import json
import os
import select
from pathlib import Path
import subprocess as sp
import tarfile
import tempfile
import time

BIN = Path("bin/redispilot").resolve()
# Previous local acceptance build, before any release repackaging.
PREVIOUS = {
    "1.2.7": "4c883a3b2e1b69abcd8e816588f19e44a6d99e6ec1cc7bee6c4134442924d57b",
    "1.2.6": "90549d2002af6d4fa1107cf6f828275fb8c2b9473f4ce94765fa225637cf58e1",
    "1.2.5": "440257cbe28d6fcd8e93a1f26aa3adcde68c147cd5deb850eaf5714a67bc8853",
    "1.2.4": "b4500f27ffc95022f84466a9178948b199d52c3dc838b88027d26d853d770e48",
    "1.2.3": "1c6d5c1d8e4196ec8b3c4b30e790503c52bce9d7459be8167e62ce0264a76b7a",
    "1.2.2": "0e0b3b3716fbf80d63c4e8624c6d6e00030d79dee9d10937b2042dd0552ba395",
    "1.2.1": "578aa80c45e62f7607ee8502bc0fd71beabe9d140c3c4d90e9b857fb4e3567c9",
    "1.2.0": "1212dfbddb6045b30951a84de44b52ab7ab4cc48ba00dc08c4f69ee5389624ed",
    "1.1.2": "79fcba9c95492f7855c6cfb126c7d48d60fddec086e7ea7cfe3c004077f14ec1",
    "1.1.1": "a2fa2d0a8cc41ab8ada4977ce09b25a3c6fba58d46d911012cf8c14910ad9166",
    "1.1.0": "772983af5b80c4160ac4c1a3fdb3a78fcf491eb439eb9995810faf030ac4bbbf",
    "1.0.2": "b39f07570999740103a1be14add3e35385bbcf35c12573ca46a126f4305e909f",
    "1.0.1": "c63bfc1ddff87da524845d4228f03dd84ec6b7c7c0207e539795164558bb83d2",
    "1.0.0": "45a46f621b1cd07e54945b0137dbc95c91d03d9e7f0ee1e546d1abbdaefc7407",
    "1.0.0-rc.6": "772dd0e5ecb85ed7b2cd31fc97a9a3aacf4c46174adb58e4234fba955d2299b4",
    "1.0.0-rc.5": "7d7c9ed6218fb2136b882276e57698a3c297352ad40064dc079cee33c44ecd63",
    "1.0.0-rc.4": "f9641b5d5e3652a3c3e345a29bfbe757e03116629bd7bf82b091ca1992595f97",
    "1.0.0-rc.3": "c81d967c373cb2825c2a10c4eee079aa3c264cf6165326387e1898e9d67f0c03",
    "1.0.0-rc.2": "c8c35730521949922c5c0e9c5db684d5676e981276f33235e6647e4a504318eb",
    "0.3.0": "d25ee7164439a54a17ebe08469c50e19c31a44d0e96d19b16a729fee57b180ef",
    "1.0.0-rc.1": "eb667658a323c3fde1292af10db453d2b04060450942c664a5bf39cccb1ad934",
}


def unpack(version, root):
    name = f"redispilot-{version}-darwin-amd64"
    archive = Path("dist", name + ".tar.gz")
    if version == "0.3.0":
        archive = Path(os.environ.get("RP_TEST_PREVIOUS", archive))
    pins = {PREVIOUS[version]}
    # Two separately accepted 1.2.0 builds share the version string.
    if version == "1.2.0":
        pins.add("3d4b7535d84b9e3249810377a37071eaa11eecd35b5901a38644c745c3011456")
    assert hashlib.sha256(archive.read_bytes()).hexdigest() in pins
    exe = root / ("prev-" + version)
    with tarfile.open(archive) as tar:
        exe.write_bytes(tar.extractfile(name + "/redispilot").read())
    exe.chmod(0o700)
    return exe


def exercise(root, version, first, clean):
    state = root / (version + ("-clean" if clean else "-crash"))
    opt = dict(cwd=root, env=dict(HOME=str(root), PATH=os.environ["PATH"]))

    def cli(*args, request=b""):
        return sp.run([BIN, "-dir", state, *args], **opt, capture_output=True,
                      input=request, timeout=12)

    proc = sp.Popen([first, "-dir", state, "local"], **opt,
                    stdout=sp.DEVNULL, stderr=sp.DEVNULL)
    try:
        for _ in range(250):
            if (state / "runtime.json").exists():
                break
            time.sleep(.02)
        assert (state / "rp.sock").is_socket() and proc.poll() is None
        assert json.loads((state / "runtime.json").read_text())["Version"] == version
        if version != VERSION:
            assert cli("auto", "-manual").returncode != 0
            assert proc.poll() is None
        if clean:
            proc.terminate()
        else:
            proc.kill()
        proc.wait(6)
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait(5)
    assert (state / "rp.sock").exists() == (not clean)
    assert json.loads(cli("doctor").stdout)["state"] == "offline"
    # Keep stdin open until the new service returns its actual MCP identity.
    with sp.Popen([BIN, "-dir", state, "auto", "-idle", "1s"], **opt,
                  stdin=sp.PIPE, stdout=sp.PIPE, stderr=sp.PIPE) as proxy:
        try:
            msg = dict(jsonrpc="2.0", id=1, method="initialize",
                       params=dict(protocolVersion="2025-11-25", capabilities={},
                                   clientInfo=dict(name="recovery", version="1")))
            proxy.stdin.write(json.dumps(msg).encode() + b"\n")
            proxy.stdin.flush()
            assert select.select([proxy.stdout], [], [], 12)[0]
            line = proxy.stdout.readline()
            assert line, "new proxy failed to start"
            info = json.loads(line)["result"]["serverInfo"]
            assert info["version"] == VERSION
            proxy.stdin.close()
            assert proxy.wait(6) == 0
        finally:
            if proxy.poll() is None:
                proxy.kill()
                proxy.wait(5)
    for _ in range(200):
        if not (state / "rp.sock").exists():
            break
        time.sleep(.025)
    assert not (state / "rp.sock").exists()
    print(version, "clean" if clean else "crash", "-> candidate handshake and idle exit OK")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(dir="/tmp", prefix="rp-up-") as tmp:
        root = Path(tmp)
        exercise(root, VERSION, BIN, False)
        for version in PREVIOUS:
            old = unpack(version, root)
            for clean in (True, False):
                exercise(root, version, old, clean)
