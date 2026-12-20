from pathlib import Path
import hashlib,plistlib,sys,tempfile,unittest
sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"scripts"))
from deploy import stage

class Deployment(unittest.TestCase):
    def test_private(self):
        with tempfile.TemporaryDirectory() as temp:
            root=Path(temp).resolve()
            fake=root/"binary"
            fake.write_bytes(b"fixture")
            digest=hashlib.sha256(fake.read_bytes()).hexdigest()
            for name in ("server.pem","server.key","clients"):
                (root/name).write_bytes(b"never-include")
                (root/name).chmod(0o600)
            with self.assertRaises(ValueError):
                stage(root,fake,"wrong")
            (root/"clients").chmod(0o644)
            with self.assertRaises(ValueError):
                stage(root,fake,digest)
            (root/"clients").chmod(0o600)
            entry=stage(root,fake,digest)
            with self.assertRaises(FileExistsError):
                stage(root,fake,digest)
            data=(entry/"local.redispilot.reader.plist").read_bytes()
            self.assertNotIn(b"never-include",data)
            args=plistlib.loads(data)["ProgramArguments"]
            self.assertEqual(args[0],str(entry/"redispilot"))
            self.assertFalse({"-manage","-interactive","-allow-write","-allow-delete"} & set(args))
            self.assertTrue({"-no-skill","-tls-cert","-tls-key","-clients","-audit"} <= set(args))

if __name__=="__main__":
    unittest.main(verbosity=2)
