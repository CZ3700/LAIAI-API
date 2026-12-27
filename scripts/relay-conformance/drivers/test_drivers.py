import copy
import unittest

import run as probe


class DriverTest(unittest.TestCase):
    def test_spark_ws_has_an_independent_handshake_and_terminal(self):
        p, = probe.Spark.profiles()
        self.assertEqual((18, "spark_ws"), (p["id"], p["provider"]))
        call = dict(path="/v3.5/chat", model=p["model"], stream=True, post=False,
                    auth="spark-signature", matches=True)
        row = dict(id=18, kind="stream", status=101, valid=True, error=False,
                   role="assistant", model="", text=probe.answer(p), mime="websocket",
                   done=1, finish=["2"], calls=[call])
        self.assertEqual([], probe.failures(p, row, True))
        self.assertIn("wire", probe.failures(p, dict(row, calls=[dict(call, post=True)]), True))
        self.assertIn("wire", probe.failures(p, dict(row, calls=[dict(call, auth="invalid")]), True))
        self.assertIn("wire", probe.failures(p, dict(row, calls=[call, call]), True))
        self.assertIn("success", probe.failures(p, dict(row, status=200), True))
        self.assertIn("terminal", probe.failures(p, dict(row, done=0), True))
        self.assertIn("delivery", probe.failures(p, dict(row, finish=[]), True))
        wire = dict(row, status=200, model=p["model"], mime="text/event-stream", finish=["stop"])
        self.assertEqual([], probe.failures(p, wire))
        alt = dict(call, auth="spark-username")
        self.assertEqual([], probe.failures(p, dict(wire, calls=[alt])))
        self.assertIn("wire", probe.failures(p, dict(row, calls=[alt]), True))
        self.assertIn("delivery", probe.failures(p, dict(wire, model="")))
        failed = dict(row, kind="refused", error=True, done=0, finish=[], role="", text="")
        self.assertEqual([], probe.failures(p, failed, True))
        self.assertIn("rejection", probe.failures(p, dict(failed, status=200), True))
        refused = dict(failed, status=502, mime="application/json")
        self.assertEqual([], probe.failures(p, refused))
        self.assertIn("rejection", probe.failures(p, dict(refused, error=False)))
        self.assertIn("rejection", probe.failures(p, dict(refused, text="partial")))

    def test_network_overlay_requires_the_pinned_dialer(self):
        with self.assertRaises(ValueError):
            probe.Spark.inject_loopback("package xunfei\n")

    def test_scoped_app_is_a_separate_control_for_the_same_models(self):
        anon = probe.Apps.profiles()
        scoped = probe.ScopedApps.profiles()
        self.assertEqual([p["id"] for p in scoped], [37, 49])
        self.assertEqual([dict(p, dialect="scoped_app") for p in anon], scoped)
        self.assertNotEqual(probe.Apps.SCOPE, probe.ScopedApps.SCOPE)
        self.assertEqual(anon, probe.Apps.profiles())

    def test_coze_preserves_own_blocking_transport_and_checks_final_reply(self):
        _, p = probe.Apps.profiles()
        self.assertEqual((49, "https://api.coze.com"), (p["id"], p["target"]))
        self.assertEqual("/v3/chat", probe.endpoint(p, "json"))
        row = copy.deepcopy(self.row)
        row.update(id=p["id"], model=p["model"], text=probe.answer(p))
        call = row["calls"][0]
        call.update(model=p["model"], path="/v3/chat", auth="bearer")
        self.assertEqual([], probe.failures(p, row))
        self.assertEqual([], probe.failures(p, dict(row, finish=["completed"]), direct=True))
        self.assertIn("terminal", probe.failures(p, dict(row, done=0)))
        plain = dict(row, kind="json", mime="application/json", done=0)
        self.assertEqual([], probe.failures(p, plain, arm="candidate"))
        self.assertIn("wire", probe.failures(p, dict(plain, calls=[call, call]), arm="candidate"))
        post = dict(call, stream=False)
        gets = [dict(post, post=False, path="/v3/chat/" + suffix + "?conversation_id=100&chat_id=200")
                for suffix in ("retrieve", "message/list")]
        self.assertIn("wire", probe.failures(p, dict(plain, calls=[post]), arm="new_api"))
        self.assertEqual([], probe.failures(p, dict(plain, calls=[post, *gets]), arm="new_api"))
        self.assertIn("wire", probe.failures(p, dict(plain, calls=[post, *gets[::-1]]), arm="new_api"))
        self.assertIn("wire", probe.failures(p, dict(plain, calls=[post, gets[0], dict(gets[1], auth="invalid")]), arm="new_api"))

    def test_dify_requires_one_message_application_and_client_termination(self):
        app, _ = probe.Apps.profiles()
        self.assertEqual(37, app["id"])
        self.assertEqual("https://api.dify.ai", app["target"])
        self.assertEqual("/v1/chat-messages", probe.endpoint(app, "stream"))
        row = copy.deepcopy(self.row)
        row.update(id=app["id"], model=app["model"], text=probe.answer(app))
        call = row["calls"][0]
        call.update(model=app["model"], path="/v1/chat-messages", auth="bearer")
        self.assertEqual([], probe.failures(app, row))
        for change in (dict(stream=False), dict(matches=False), dict(auth="invalid"), dict(path="/v1/workflows/run")):
            observed = dict(row, calls=[dict(call, **change)])
            self.assertIn("wire", probe.failures(app, observed))
        self.assertIn("delivery", probe.failures(app, dict(row, model="")))
        self.assertIn("terminal", probe.failures(app, dict(row, done=0)))
        self.assertEqual([], probe.failures(app, dict(row, finish=["message_end"]), direct=True))
        self.assertIn("delivery", probe.failures(app, dict(row, finish=["message_end"])))

    def test_cloud_registrations_preserve_host_and_auth_contracts(self):
        aws, gcp = probe.Cloud.profiles()
        self.assertEqual((33, 41), (aws["id"], gcp["id"]))
        self.assertEqual("https://bedrock-runtime.us-east-1.amazonaws.com", aws["target"])
        self.assertEqual("https://aiplatform.googleapis.com", gcp["target"])
        self.assertEqual("/model/us.amazon.nova-lite-v1:0/converse-stream", probe.endpoint(aws, "stream"))
        self.assertEqual("/v1/publishers/google/models/gemini-2.5-flash:streamGenerateContent?alt=sse",
                         probe.endpoint(gcp, "stream"))
        for p in [aws, gcp]:
            row = copy.deepcopy(self.row)
            row.update(id=p["id"], model=p["model"], text=probe.answer(p))
            call = row["calls"][0]
            call.update(model=p["model"], path=probe.endpoint(p, "stream"),
                        auth="bearer" if p is aws else "x-goog-api-key")
            self.assertEqual([], probe.failures(p, row))
            call["path"] = "unexpected"
            self.assertIn("wire", probe.failures(p, row))
            call["path"] = probe.endpoint(p, "stream")
            call["auth"] = "invalid"
            self.assertIn("wire", probe.failures(p, row))
            if p is gcp:
                call["auth"] = "query-key"
                self.assertIn("wire", probe.failures(p, row))
                self.assertEqual([], probe.failures(p, row, arm="new_api"))
            else:
                call["auth"] = "bearer"
                call.update(path="/model/" + p["model"] + "/invoke", stream=False)
                self.assertIn("wire", probe.failures(p, row, arm="new_api"))
                row.update(kind="json", done=0, mime="application/json")
                self.assertEqual([], probe.failures(p, row, arm="new_api"))
                self.assertIn("wire", probe.failures(p, row))

    def test_native_ollama_is_not_an_extra_driver(self):
        native, = probe.Ollama.profiles()
        compat = next(p for p in probe.profiles() if p["id"] == 4)
        self.assertEqual(compat["model"], native["model"])
        self.assertEqual("ollama", native["provider"])
        self.assertEqual("/api/chat", probe.endpoint(native, "stream"))
        self.assertEqual("/v1/chat/completions", probe.endpoint(compat, "stream"))
        row = self.row
        row.update(id=4, model=native["model"], text=probe.answer(native), mime="application/x-ndjson")
        row["calls"][0].update(model=native["model"], path="/api/chat")
        self.assertEqual([], probe.failures(native, row, direct=True))
        self.assertIn("terminal", probe.failures(native, row))
        row["mime"] = "text/event-stream"
        self.assertEqual([], probe.failures(native, row))
        self.assertIn("wire", probe.failures(compat, row))
        row["done"] = 2
        self.assertIn("terminal", probe.failures(native, row))

    def test_native_ollama_isolated_manifest(self):
        rows = [dict(self.row, kind=k, id=4) for k in probe.KINDS]
        self.assertEqual(5, len(probe.Ollama.index(rows)))
        self.assertRaises(ValueError, probe.index, rows)
        self.assertRaises(ValueError, probe.Ollama.index, rows[:-1])
        self.assertRaises(ValueError, probe.Ollama.index, rows + rows)

    def setUp(self):
        self.profiles = probe.profiles()
        self.p = self.profiles[0]
        self.row = dict(
            id=self.p["id"],
            kind="stream",
            status=200,
            mime="text/event-stream",
            text=probe.answer(self.p),
            role="assistant",
            finish=["stop"],
            done=1,
            valid=True,
            error=False,
            model=self.p["model"],
            calls=[
                dict(
                    path="/v1/chat/completions",
                    model=self.p["model"],
                    stream=True,
                    matches=True,
                    auth="bearer",
                    post=True,
                )
            ],
        )

    def test_positive_requires_target_delivery_and_single_termination(self):
        self.assertEqual(probe.failures(self.p, self.row), [])
        for k, bad in dict(
            text="wrong",
            finish=[],
            done=0,
            status=429,
            mime="application/json",
            role="user",
            valid=1,
            model="different",
            error=True,
            calls=[],
        ).items():
            with self.subTest(k=k):
                self.assertTrue(probe.failures(self.p, dict(self.row, **{k: bad})))
        for k in self.row["calls"][0]:
            edited = copy.deepcopy(self.row)
            edited["calls"][0][k] = ""
            self.assertTrue(probe.failures(self.p, edited))
        edited = dict(self.row, calls=self.row["calls"] * 2)
        self.assertTrue(probe.failures(self.p, edited))

    def test_negative_requires_real_rejection(self):
        for kind, code in [("unauthorized", 401), ("unrouted", 503), ("refused", 400)]:
            calls = []
            if kind == "refused":
                calls = [dict(self.row["calls"][0], stream=False)]
            row = dict(
                self.row,
                status=code,
                valid=True,
                error=True,
                kind=kind,
                text="",
                role="",
                done=0,
                finish=[],
                mime="application/json",
                model="",
                calls=calls,
            )
            self.assertEqual(probe.failures(self.p, row), [])
            for k, v in dict(
                valid=False,
                error=False,
                text=probe.answer(self.p),
                status=200,
                calls=[] if calls else self.row["calls"],
            ).items():
                self.assertTrue(probe.failures(self.p, dict(row, **{k: v})))

    def test_azure_requires_deployment_api_version_and_matching_key_header(self):
        p = next(p for p in self.profiles if p["id"] == 3)
        endpoint = "/openai/deployments/g2-chat-03/chat/completions?api-version=2024-08-01-preview"
        row = dict(self.row, id=3, model=p["model"], text=probe.answer(p))
        call = dict(row["calls"][0], model=p["model"], path=endpoint, auth="api-key")
        self.assertEqual(probe.failures(p, dict(row, calls=[call])), [])
        for change in [dict(auth="bearer"), dict(auth="invalid"),
                       dict(path=endpoint.split("?")[0]), dict(path="/v1/chat/completions"),
                       dict(path=endpoint.replace("-03", "-04"))]:
            self.assertIn("wire", probe.failures(p, dict(row, calls=[dict(call, **change)])))

    def test_tokenhub_and_custom_paths(self):
        by_id = {p["id"]: p for p in self.profiles}
        for channel, provider, path in (
            (23, "hunyuan", "/v1/chat/completions"),
            (35, "advanced_custom", "/v1/text/chatcompletion_v2"),
            (58, "advanced_custom", "/g2/custom/chat"),
        ):
            p = by_id[channel]
            self.assertEqual(p["provider"], provider)
            for kind in ("json", "stream"):
                self.assertEqual(probe.endpoint(p, kind), path)
        self.assertFalse(by_id[23]["override"])
        self.assertEqual({p["id"] for p in self.profiles if p["override"]}, {35, 58})

    def test_inventory_matrix_must_not_shrink(self):
        self.assertEqual(len(self.profiles), 36)
        self.assertEqual(len(set(p["model"] for p in self.profiles)), 36)
        self.assertEqual({p["id"]: p["provider"] for p in self.profiles if p["id"] in (3, 4)},
                         {3: "azure", 4: "ollama"})
        self.assertEqual(len(probe.KINDS), 5)
        with self.assertRaises(ValueError):
            probe.index([self.row])
        with self.assertRaises(ValueError):
            probe.index([self.row] * 180)
        self.assertEqual(
            {p["id"]: p["target"] for p in self.profiles if p["id"] in (17, 39, 46)},
            {17: "/compatible-mode/v1", 39: "/client/v4/accounts/g2local/ai/v1", 46: "/v2"},
        )

    def test_messages_and_gemini_paths_are_not_openai(self):
        for channel, header, native_finish, native_role, native_done, path in (
            (14, "x-api-key", "end_turn", "assistant", 1, "/v1/messages"),
            (24, "x-goog-api-key", "STOP", "model", 0, "/v1beta/models/g2-chat-24:streamGenerateContent?alt=sse"),
        ):
            with self.subTest(channel=channel):
                p = next(p for p in self.profiles if p["id"] == channel)
                call = dict(self.row["calls"][0], model=p["model"], auth=header, path=path)
                row = dict(self.row, id=channel, model=p["model"], text=probe.answer(p), calls=[call])
                self.assertEqual(probe.failures(p, row), [])
                native = dict(row, role=native_role, finish=[native_finish], done=native_done)
                self.assertEqual(probe.failures(p, native, direct=True), [])
                self.assertTrue(probe.failures(p, row, direct=True))
                self.assertTrue(probe.failures(p, native))
                for k, v in dict(path="/v1/chat/completions", auth="bearer", stream=False, matches=False).items():
                    self.assertIn("wire", probe.failures(p, dict(row, calls=[dict(call, **{k: v})])))
                if channel == 24:
                    self.assertEqual(probe.endpoint(p, "json"), "/v1beta/models/g2-chat-24:generateContent")
                    self.assertIn("wire", probe.failures(p, dict(row, calls=[dict(call, path=path.split("?")[0])])))

    def test_witness_rejects_duplicate_keys_and_unknown_properties(self):
        with self.assertRaises(ValueError):
            probe.parse('{"status":200,"status":401}')
        with self.assertRaises(ValueError):
            probe.index([dict(self.row, extra="unexpected")])
