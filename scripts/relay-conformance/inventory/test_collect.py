import unittest

import collect as c


def route(path, plugin="", method="POST"):
    return dict(Path=path, Method=method, Plugin=plugin, Handler="relay")


def local_entry(path, gate="", method="POST"):
    return (method, path, gate)


class RoutingTest(unittest.TestCase):
    def check(self, local, ref, expected, actions=()):
        result = c.comparison(local, ref, actions)
        self.assertEqual((result[1], result[3]), expected, result)
        return result[0]

    def test_mj_named_modes_only(self):
        ref = route("/:mode/mj/submit/blend")
        local = [local_entry("/" + v + "/mj/submit/:action", "midjourney")
                 for v in ("fast", "relax", "turbo")]
        self.check(local[:2], ref, ("未支持", ""), ("blend",))
        self.check(local, ref, ("未支持", ""), ("imagine",))
        result = self.check(local, ref, ("未测", "midjourney"), ("blend",))
        self.assertIn("fast", result)
        self.assertIn("relax", result)
        self.assertIn("turbo", result)
        self.check(local, route("/any/mj/submit/blend"), ("未支持", ""), ("blend",))

    def test_path_alone_does_not_imply_dispatch(self):
        v = [local_entry("/v1/videos/*rest", method="GET")]
        self.check(v, route("/v1/videos/:id", method="GET"), ("未测", ""))
        self.check(v, route("/v1/videos/:id/content", method="GET"), ("未测", ""))
        self.check(v, route("/v1/videos/foo/:id", method="GET"), ("未支持", ""))
        self.check(v, route("/v1/videos/:id/foo", method="GET"), ("未支持", ""))
        self.check(v, route("/v1/videos/text2video/:id", "kling", "GET"), ("未支持", ""))
        v.append(local_entry("/v1/videos/text2video", "kling"))
        self.check(v, route("/v1/videos/text2video/:id", "kling", "GET"), ("未测", "kling"))
        self.check(v, route("/v1/videos/:request_id", "xai", "GET"), ("未支持", ""))
        v.append(local_entry("/xai/v1/videos/:request_id", "xai", "GET"))
        self.check(v, route("/v1/videos/:request_id", "xai", "GET"), ("未测", "xai"))

    def test_google_wildcard(self):
        v = [local_entry("/v1beta/models/*action")]
        self.check(v, route("/v1beta/models/*path"), ("未测", ""))
        self.check(v, route("/v1beta/models/:model", "google"), ("未支持", ""))
        v.append(local_entry("/google/v1beta/models/:model", "google"))
        self.check(v, route("/v1beta/models/:model", "google"), ("未测", "google"))
        self.check(v, route("/v1beta/models/:model/unknown", "google"), ("未支持", ""))

    def test_missing_reference_handler(self):
        path = "/v1/models/:model"
        ref = route(path, method="GET")
        local = [local_entry("/v1/models/:id", method="GET")]
        self.check(local, route(path), ("未支持", ""))
        self.check(local, ref, ("未测", ""))
        self.check(local, {**ref, "Handler": c.PLACEHOLDER}, ("不参与", ""))
        self.check(local, route("/pg/test"), ("不参与", ""))

    def test_distinct_vendor_and_text_channel(self):
        providers = {"xai": "xai", "xaivideo": "xai_video", "volcengine": "volcengine"}
        self.assertEqual(c.plugin_mapping(providers, "xai"), "xai_video")
        self.assertEqual(c.plugin_mapping(providers, "doubao"), "volcengine")
        self.assertFalse(c.plugin_mapping({"xai": "xai"}, "xai"))


if __name__ == "__main__":
    unittest.main()
