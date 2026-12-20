"""Run a local-only formula in a disposable copy of Homebrew, never in the real prefix."""
from release_version import VERSION
import hashlib, json, os, shutil, subprocess as sp, tempfile
from pathlib import Path
archive=next(Path('dist').resolve().glob(f'redispilot-{VERSION}-darwin-*.tar.gz'))
sha=hashlib.sha256(archive.read_bytes()).hexdigest()
src=Path(sp.check_output(['brew','--repository'],text=True).strip())
with tempfile.TemporaryDirectory(dir='/tmp',prefix='rpb-') as tmp:
    root=Path(tmp).resolve()
    (root/'build').mkdir()
    prefix=root/'brew'
    for folder in ['bin','Library/Homebrew']:
        shutil.copytree(src/folder,prefix/folder,symlinks=True)
    tap=prefix/'Library/Taps/isolated/homebrew-runtime/Formula'
    tap.mkdir(parents=True)
    (tap/'redispilot.rb').write_text(f'''class Redispilot < Formula
  desc "Local RedisPilot candidate"
  homepage "https://example.invalid/redispilot"
  url "{archive.as_uri()}"
  version "{VERSION}"
  sha256 "{sha}"
  def install
    bin.install "redispilot"
    pkgshare.install "CHANGELOG.md", "ROADMAP.md", "skills", "docs", "examples", "packaging", "README.md", "README.en.md", "README.zh-CN.md", "QUICKSTART.md", "CANDIDATE.md", "CONTRIBUTING.md", "SECURITY.md", "third-party"
  end
end
''')
    env=dict(PATH='/usr/bin:/bin:/usr/sbin:/sbin',HOME=str(root),HOMEBREW_NO_AUTO_UPDATE='1',
             HOMEBREW_NO_ANALYTICS='1',HOMEBREW_NO_INSTALL_FROM_API='1',HOMEBREW_NO_INSTALL_CLEANUP='1',
             HOMEBREW_TEMP=str(root/'build'),HOMEBREW_CACHE=str(root/'cache'),HOMEBREW_LOGS=str(root/'logs'),HOMEBREW_NO_ENV_HINTS='1')
    brew=prefix/'bin/brew'
    def query(*args):
        return Path(sp.check_output([brew,*args],env=env,cwd=root,text=True).strip()).resolve()
    if query('--prefix')!=prefix or query('--cellar')!=prefix/'Cellar':
        raise RuntimeError("unsafe install location")
    sp.run([brew,'install','--formula','isolated/runtime/redispilot'],env=env,cwd=root,check=True,timeout=120)
    exe=prefix/'bin/redispilot'
    assert prefix in exe.resolve().parents
    assert json.loads(sp.check_output([exe,'-dir',root/'state','list'],env=env,cwd=root))['connections']==[]
    print("Homebrew local tap OK; isolated Cellar and clean state")
