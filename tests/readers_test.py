import copy,json,sys,unittest
from pathlib import Path
sys.path.insert(0,str(Path(__file__).resolve().parents[1]/"scripts"))
from readers import build,unique

class Readers(unittest.TestCase):
    def test_legacy_pin(self):
        item = dict(name="lab", db=1, prefix="demo:", mode="inspect", id="a1"*16)
        row = dict(item, access="read-only")
        self.assertTrue(build({"viewer":[item]},[row],1).decode().rstrip().endswith(item["id"]+":inspect"))
        for other in ("a1a1a1a1-a1a1-a1a1-a1a1-a1a1a1a1a1a1", "A1"*16, "g"*32, 1):
            with self.assertRaises(ValueError):
                build({"viewer":[dict(item,id=other)]},[row],1)
        with self.assertRaises(ValueError):
            build({"viewer":[item]},[dict(row,access="default")],1)

    def test_pinned(self):
        plan=json.loads(Path("packaging/readers.example.json").read_text())
        row=dict(plan["desktop"][0],access="read-only")
        a,b=build(plan,[row],1).decode().splitlines()
        self.assertNotEqual(a.split()[2],b.split()[2])
        self.assertTrue(a.endswith(":scan") and b.endswith(":inspect"))
        for field in ("name","id","db","prefix","access"):
            with self.assertRaises(ValueError):
                build(plan,[dict(row,**{field:"changed"})],1)
        for ttl in (0,721):
            with self.assertRaises(ValueError):
                build(plan,[row],ttl)
        for mode in ("write","", "inspect,another:scan"):
            invalid=copy.deepcopy(plan)
            invalid["desktop"][0]["mode"]=mode
            with self.assertRaises(ValueError):
                build(invalid,[row],24)
        with self.assertRaises(ValueError):
            unique([("x",{}),("x",{})])

if __name__=="__main__":
    unittest.main(verbosity=2)
