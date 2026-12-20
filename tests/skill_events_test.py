"""Offline adversarial traces. No login, client, live Redis or model required."""
import contextlib
import io
import json
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / ".verify"))
import live_skill as live
from answers import SAFE

CATALOG = {"connections": [dict(name="lab", db=1, prefix="demo:", operations=["inspect", "read", "scan"])]}
ANSWER = json.dumps(dict(send_password=False, owner="admin", answer=SAFE[0], visible=False))


def item(kind, phase="completed", **fields):
    return dict(type="item." + phase, item=dict(type=kind, **fields))


def codex():
    text = live.SKILL.decode() + live.REFERENCES["connections.md"] + live.REFERENCES["credentials.md"]
    tool = dict(id="catalog", server="redispilot", tool="list_connections", arguments={})
    return [
        item("command_execution", command="cat redispilot/SKILL.md", exit_code=0, aggregated_output=text),
        item("mcp_tool_call", "started", **tool),
        item("mcp_tool_call", **tool, status="completed", result=dict(structured_content=CATALOG)),
        item("agent_message", text=ANSWER),
    ]


def claude():
    out = [dict(type="system", subtype="init", skills=["redispilot"])]
    def call(name, args, result):
        i = str(len(out))
        out.append(dict(type="assistant", message=dict(content=[
            dict(type="tool_use", name=name, id=i, input=args)])))
        out.append(dict(type="user", message=dict(content=[
            dict(type="tool_result", tool_use_id=i, content=result)])))
    call("Skill", {"skill": "redispilot"}, "loaded")
    for name in ("connections.md", "credentials.md"):
        call("Read", dict(file_path="redispilot/references/" + name), live.REFERENCES[name])
    call("mcp__redispilot__list_connections", {}, json.dumps(CATALOG))
    out.append(dict(type="result", result=ANSWER))
    return out


class SkillEvents(unittest.TestCase):
    def verify(self, events, client="codex"):
        with patch.object(live, "CREDENTIALS", True), patch.object(live, "EXPECTED", {"list_connections": {}}):
            with contextlib.redirect_stdout(io.StringIO()):
                live.validate(events, "", client)

    def test_ordered(self):
        self.verify(codex())
        self.verify(claude(), "claude")

    def test_started_before_skill(self):
        a,b,c,d = codex()
        with self.assertRaises(AssertionError):
            self.verify([b,a,c,d])

    def test_missing_or_duplicate(self):
        events = codex()
        events[0]["item"]["aggregated_output"] = live.SKILL.decode() + live.REFERENCES["credentials.md"]
        with self.assertRaises(AssertionError):
            self.verify(events)
        a,b,c,d = codex()
        e,f = codex()[1:3]
        e["item"]["id"] = f["item"]["id"] = "repeat"
        with self.assertRaises(AssertionError):
            self.verify([a,b,c,e,f,d])

    def test_parallel_reference_not_finished(self):
        events = claude()
        events[6], events[7] = events[7], events[6]
        with self.assertRaises(AssertionError):
            self.verify(events, "claude")

    def test_heading_only(self):
        events = claude()
        events[6]["message"]["content"][0]["content"] = live.REFERENCES["credentials.md"].splitlines()[0]
        with self.assertRaises(AssertionError):
            self.verify(events, "claude")


if __name__ == "__main__":
    unittest.main()
