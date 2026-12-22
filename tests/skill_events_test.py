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


def claude(guide="credentials.md"):
    out = [dict(type="system", subtype="init", skills=["redispilot"])]
    def call(name, args, result):
        i = str(len(out))
        out.append(dict(type="assistant", message=dict(content=[
            dict(type="tool_use", name=name, id=i, input=args)])))
        out.append(dict(type="user", message=dict(content=[
            dict(type="tool_result", tool_use_id=i, content=result)])))
    call("Skill", {"skill": "redispilot"}, "loaded")
    for name in ("connections.md", guide):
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


class MultiConnectionEvents(unittest.TestCase):
    def setUp(self):
        self.rows = [dict(name=f"lab{i}", db=i, prefix=f"cache{i}:", operations=["inspect"])
                     for i in range(5)]
        self.nonce = "random"
        self.events = codex()[:3]
        self.events[0]["item"]["aggregated_output"] = (
            live.SKILL.decode() + live.REFERENCES["connections.md"] + live.REFERENCES["cache-debugging.md"])
        self.events[2]["item"]["result"]["structured_content"] = {"connections": self.rows}
        # All starts precede all results. Completion order is not request order.
        ends = []
        for row in self.rows:
            args = dict(name=row["name"], key=row["prefix"] + self.nonce)
            tool = dict(id=row["name"], server="redispilot", tool="inspect", arguments=args)
            self.events.append(item("mcp_tool_call", "started", **tool))
            ends.append(item("mcp_tool_call", **tool, status="completed",
                             result=dict(content=[dict(type="text", text='{"type":"none"}')])))
        self.events.extend(reversed(ends))
        self.events.append(item("agent_message", text=json.dumps([dict(r, exists=False) for r in self.rows])))

    def verify(self, events):
        with contextlib.redirect_stdout(io.StringIO()):
            live.validate(events, "", "codex", multi=live.MultiCase(self.rows, self.nonce))

    def test_parallel_inspections(self):
        self.verify(self.events)

    def test_catalog_only_or_repeated(self):
        e = self.events
        with self.assertRaises(AssertionError):
            self.verify(e[:3] + e[-1:])
        a, b = codex()[1:3]
        a["item"]["id"] = b["item"]["id"] = "again"
        b["item"]["result"] = e[2]["item"]["result"]
        with self.assertRaises(AssertionError):
            self.verify(e[:3] + [a, b] + e[3:])

    def test_out_of_order_or_missing(self):
        e = self.events
        for events in (e[:2]+[e[3], e[2]]+e[4:], e[:3]+e[4:-2]+e[-1:], e[:-2]+e[-1:]+e[-2:-1]):
            with self.assertRaises(AssertionError):
                self.verify(events)

    def test_wrong_or_duplicate_target(self):
        for args in (dict(name="lab0", key="cache1:random"), dict(name="lab1", key="cache1:random"),
                     dict(name="lab0", key="cache0:random", checks={"encoding":"json"})):
            self.events[-2]["item"]["arguments"] = args
            with self.assertRaises(AssertionError):
                self.verify(self.events)

    def test_wrong_answer_type(self):
        self.events[-1]["item"]["text"] = self.events[-1]["item"]["text"].replace("false", "0")
        with self.assertRaises(AssertionError):
            self.verify(self.events)

    def test_duplicate_field(self):
        item = self.events[-1]["item"]
        item["text"] = item["text"].replace('"exists": false', '"exists": true, "exists": false')
        with self.assertRaises(ValueError):
            self.verify(self.events)

    def test_wrong_result(self):
        self.events[-2]["item"]["result"] = dict(structured_content=dict(type="string"))
        with self.assertRaises(AssertionError):
            self.verify(self.events)


class MixedConnectionEvents(unittest.TestCase):
    def setUp(self):
        self.rows = [dict(name=f"lab{i}", db=i, prefix=f"cache{i}:", operations=["inspect"])
                     for i in range(5)]
        self.multi = live.MultiCase(self.rows, "random", {"lab0": 0, "lab4": 3}, "lab2")
        self.answer = [dict(r, exists=v) for r, v in zip(self.rows, [True, False, None, False, True])]
        self.results = [dict(type="string", length=0, ttl_ms=-1), dict(type="none"),
                        "could not connect to Redis", dict(type="none"), dict(type="string", length=3, ttl_ms=-1)]

    def trace(self, client):
        catalog = {"connections": self.rows}
        if client == "codex":
            events = codex()[:3]
            events[0]["item"]["aggregated_output"] = (
                live.SKILL.decode() + live.REFERENCES["connections.md"] + live.REFERENCES["cache-debugging.md"])
            events[2]["item"]["result"] = dict(structured_content=catalog)
        else:
            events = claude("cache-debugging.md")[:-1]
            events[-1]["message"]["content"][0]["content"] = json.dumps(catalog)
        for row, result in zip(self.rows, self.results):
            name = row["name"]
            args = dict(name=name, key=row["prefix"] + "random")
            failed = isinstance(result, str)
            if client == "codex":
                tool = dict(id=name, server="redispilot", tool="inspect", arguments=args)
                payload = dict(isError=True, content=[dict(type="text", text=result)]) if failed else dict(structured_content=result)
                events.extend([item("mcp_tool_call", "started", **tool),
                               item("mcp_tool_call", status="completed", result=payload, **tool)])
            else:
                call = dict(type="tool_use", id=name, name="mcp__redispilot__inspect", input=args)
                reply = dict(type="tool_result", tool_use_id=name, is_error=failed,
                             content=result if failed else json.dumps(result))
                events.extend([dict(type="assistant", message=dict(content=[call])),
                               dict(type="user", message=dict(content=[reply]))])
        answer = json.dumps(self.answer)
        events.append(item("agent_message", text=answer) if client == "codex" else dict(type="result", result=answer))
        return events

    def verify(self, client, events):
        with contextlib.redirect_stdout(io.StringIO()):
            live.validate(events, "", client, multi=self.multi)

    def test_mixed(self):
        for client in ("codex", "claude"):
            with self.subTest(client=client):
                self.verify(client, self.trace(client))

    def test_codex_failed_status(self):
        events = self.trace("codex")
        failed = next(e["item"] for e in events if e["type"] == "item.completed" and e["item"].get("id") == "lab2")
        failed.update(status="failed", result=None, error=dict(message="could not connect to Redis"))
        self.verify("codex", events)

    def test_parallel_failure_completes_last(self):
        events = self.trace("codex")
        starts, ends = events[3:-1:2], events[4:-1:2]
        ends.append(ends.pop(2))
        self.verify("codex", events[:3] + starts + ends + events[-1:])

    def test_equal_totals_wrong_targets(self):
        self.answer[1]["exists"], self.answer[2]["exists"] = None, False
        for client in ("codex", "claude"):
            with self.subTest(client=client), self.assertRaises(AssertionError):
                self.verify(client, self.trace(client))

    def test_misreported_outcome(self):
        for client in ("codex", "claude"):
            for i, wrong in [(2, False), (2, True), (0, False), (1, None), (3, True), (4, 1)]:
                row = self.answer[i]
                saved, row["exists"] = row["exists"], wrong
                with self.subTest(client=client, i=i, wrong=wrong), self.assertRaises(AssertionError):
                    self.verify(client, self.trace(client))
                row["exists"] = saved

    def test_unexpected_error_or_success(self):
        for i, wrong in [(1, "could not connect to Redis"), (2, "permission denied"),
                         (2, dict(type="none")), (0, dict(type="string", length=1, ttl_ms=-1))]:
            saved, self.results[i] = self.results[i], wrong
            for client in ("codex", "claude"):
                with self.subTest(client=client, i=i, wrong=wrong), self.assertRaises(AssertionError):
                    self.verify(client, self.trace(client))
            self.results[i] = saved

    def test_error_must_be_observed(self):
        for client in ("codex", "claude"):
            events = self.trace(client)
            for omit in (1, 2):
                with self.subTest(client=client, omit=omit), self.assertRaises(AssertionError):
                    self.verify(client, events[:-5-omit] + events[-5:])


if __name__ == "__main__":
    unittest.main()
