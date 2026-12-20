"""Stage a private macOS LaunchAgent. No launchctl or user configuration writes."""
import argparse
import hashlib
import os
from pathlib import Path
import plistlib
import shutil
import tempfile


def stage(root, binary, checksum):
    if root.resolve()!=root or root.stat().st_uid!=os.getuid() or root.stat().st_mode & 0o077:
        raise ValueError("expected a private absolute staging directory")
    if not binary.is_file() or binary.is_symlink():
        raise ValueError("expected a regular binary")
    content=binary.read_bytes()
    if hashlib.sha256(content).hexdigest()!=checksum:
        raise ValueError("incorrect binary digest")
    for name in ("clients","server.key","server.pem"):
        f=root/name
        if f.is_symlink() or not f.is_file() or f.stat().st_uid!=os.getuid() or f.stat().st_mode & 0o077:
            raise ValueError("private deployment input unavailable")
    target=root/checksum
    if target.exists() or target.is_symlink():
        raise FileExistsError("already staged")
    args=[str(target/"redispilot"),"-dir",str(root/"state"),"http","-listen","127.0.0.1:8765",
          "-host","host.docker.internal","-clients",str(root/"clients"),"-tls-cert",str(root/"server.pem"),
          "-tls-key",str(root/"server.key"),"-no-skill","-audit"]
    data=plistlib.dumps(dict(Label="local.redispilot.reader",ProgramArguments=args,RunAtLoad=True,
                             KeepAlive=True,Umask=0o077,StandardErrorPath=str(root/"service.log")))
    tmp=Path(tempfile.mkdtemp(dir=root))
    try:
        exe=tmp/"redispilot"
        exe.write_bytes(content)
        exe.chmod(0o700)
        (tmp/"local.redispilot.reader.plist").write_bytes(data)
        tmp.rename(target)
    finally:
        if tmp.exists():
            shutil.rmtree(tmp)
    return target


if __name__=="__main__":
    cli=argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--root",type=Path,required=True)
    cli.add_argument("--binary",type=Path,required=True)
    cli.add_argument("--sha256",required=True)
    args=cli.parse_args()
    stage(args.root,args.binary,args.sha256)
    print("Staged. No service started or switched.")
