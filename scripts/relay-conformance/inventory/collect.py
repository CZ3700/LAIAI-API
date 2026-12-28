#!/usr/bin/env python3
"""Offline E05 route inventory. Results describe registrations, never certifications."""
import argparse
import csv
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
PIN = "0143253591179419b6a1a374ee8e350018dd6c66"
PLACEHOLDER = "RelayNotImplemented"
PROVIDERS = {
    "ali": "dashscope", "alibaba": "dashscope", "aws": "bedrock",
    "vertexai": "vertex", "google": "veo", "xunfei": "spark",
    "360": "ai360", "jimeng": "jimeng_video", "sunoapi": "suno",
    "tencent": "hunyuan", "newapi": "oneapi", "advancedcustom": "advanced_custom",
}
CHECKS = set(("/v1/models", "/v1/models/:id", "/v1/completions", "/v1/edits",
              "/v1/engines/:engine/embeddings", "/v1/moderations", "/v1/alpha/search",
              "/v1/tools/search", "/v1/tools/fetch"))


def collection(checkout, which, out, go):
    new = which == "newapi"
    pkg = "router" if new else "core/internal/server"
    path = out / (which + ".json")
    env = {"GOPROXY": "off", "GOWORK": "off" if new else "auto",
           "GOTOOLCHAIN": "local", "OUT_INVENTORY": str(path)}
    for key in ("PATH", "HOME", "TMPDIR", "GOMAXPROCS", "GOCACHE", "CC", "CXX",
                "GOMODCACHE", "SDKROOT", "DEVELOPER_DIR", "CGO_ENABLED"):
        if key in os.environ:
            env[key] = os.environ[key]
    with tempfile.TemporaryDirectory() as td:
        overlay = Path(td) / "overlay.json"
        overlay.write_text(json.dumps({"Replace": {
            str(checkout / pkg / "local_inventory_test.go"):
                str(HERE / (which + "_inventory_test.go.txt"))}}))
        subprocess.run([go, "test", "-overlay", str(overlay), "-count=1",
                        *([] if new else ["-tags=sonic"]),
                        "-run", "^TestOfflineRelayInventory$", "./"+pkg],
                       env=env, cwd=checkout, check=True, timeout=360)
    return json.loads(path.read_text())


def dump(path, header, rows):
    with path.open("w", encoding="utf-8", newline="") as out:
        writer = csv.writer(out, delimiter="\t", lineterminator="\n")
        writer.writerow(header)
        writer.writerows(sorted(rows))


def normalize(name):
    return re.sub(r"[^a-z0-9]", "", name.lower())


def match(pattern, reference):
    parts = pattern.strip("/").split("/")
    values = reference.strip("/").split("/")
    for i, part in enumerate(parts):
        if i >= len(values):
            return False
        if part.startswith("*"):
            return True
        if not part.startswith(":") and part != values[i]:
            return False
    return len(parts) == len(values)


# A plugin implements its own wire protocol. Its name can coincide with a
# text-only driver, so resolve plugin and channel candidates independently.
PLUGINS = {
    "alibaba": ("dashscope", "wan"),
    "doubao": ("volcengine", "modelark", "atp_video"),
    "google": ("veo",), "vertex-ai": ("vertex",),
    "hailuo": ("hailuo", "minimax_video"), "kling": ("kling", "kling_video"),
    "jimeng": ("jimeng_gateway",), "sora": ("sora",),
    "sunoapi": ("suno",), "vidu": ("vidu",), "xai": ("xai_video",),
}


def plugin_mapping(providers, name):
    return ",".join(providers[normalize(v)] for v in PLUGINS.get(name, ())
                    if normalize(v) in providers)


def driver_mapping(providers, label, driver):
    key = normalize(label)
    mapped = providers.get(key) or providers.get(normalize(PROVIDERS.get(key, "")), "")
    if mapped:
        return mapped, "待验证协议"
    if label == "Unknown":
        return "", "保留编号"
    if label == "Task Plugin":
        return "", "按插件核对"
    if label == "ChatGPT Subscription (Codex)":
        return "", "订阅渠道未映射，客户端兼容性单列"
    if label == "MidjourneyPlus":
        return "", "MJ 扩展方言待验证"
    if not driver["explicit"] and driver["adapter"] == "openai":
        return "", "参考驱动回落到 OpenAI，仍需核对特例"
    return "", "未映射"


def wildcard_allowed(pattern, path, owner):
    if "*" not in pattern:
        return True
    if pattern == "/v1/videos/*rest":
        if owner == "kling":
            return re.fullmatch(r"/v1/videos/(?:text2video|image2video)/:\w+", path)
        return re.fullmatch(r"/v1/videos/(?:generations/:\w+|:\w+(?:/content)?)", path)
    if owner == "google":
        return pattern == "/v1beta/models/*action" and path == "/v1beta/models/:model"
    return "*" in path and pattern.split("*")[0] == path.split("*")[0]


def shared_gate(local, method, path, owner):
    # Shared handlers change behavior under an explicit switch without
    # changing Gin registrations. Require a companion registration as well.
    if owner == "xai" and path.startswith("/v1/videos/"):
        gate, witness = "xai", (method, "/xai" + path)
    elif owner == "kling" and method == "GET" and path.startswith("/v1/videos/"):
        gate, witness = "kling", ("POST", path.rsplit("/", 1)[0])
    elif owner == "google" and method == "POST" and path == "/v1beta/models/:model":
        gate, witness = "google", (method, "/google" + path)
    else:
        return ""
    if any(g == gate and m == witness[0] and match(p, witness[1]) for m, p, g in local):
        return gate
    return None


def comparison(local, route, actions):
    path, owner = route["Path"], route["Plugin"]
    if PLACEHOLDER in route["Handler"]:
        return "", "不参与", "上游明确占位", ""
    if path.startswith("/pg/"):
        return "", "不参与", "内部体验入口", ""
    if path.startswith("/:mode/mj/"):
        modes = [comparison(local, dict(route, Path=path.replace(":mode", mode, 1)), actions)
                 for mode in ("fast", "relax", "turbo")]
        if any(row[1] == "未支持" for row in modes):
            return "", "未支持", "未完整匹配 fast、relax、turbo 三个固定模式", ""
        return (",".join(row[0] for row in modes), "未测",
                "只覆盖三种具名速度，未推定任意前缀",
                ",".join(sorted({row[3] for row in modes if row[3]})))
    method = route["Method"]
    candidates = [(p, g) for m, p, g in local
                  if m == method and match(p, path) and wildcard_allowed(p, path, owner)]
    switched = shared_gate(local, method, path, owner)
    if not candidates or switched is None:
        return "", "未支持", "未匹配入口或对应分派，不能由其他路径推定兼容", ""
    preferred, gate = max(candidates, key=lambda v: (v[0] == path, -v[0].count("*"),
                                                     -v[0].count(":"), len(v[0])))
    if preferred.endswith("/mj/submit/:action") and path.rsplit("/", 1)[1] not in actions:
        return preferred, "未支持", "动作不在默认白名单", ""
    return preferred, "未测", "仅结构匹配，需独立核实格式、驱动和交付", gate or switched


def operation_kind(route):
    if route["Method"] in ("GET", "HEAD", "DELETE"):
        return "upgrade" if route["Path"] in ("/v1/responses","/v1/realtime") else "none"
    if route["Path"] in ("/v1/audio/transcriptions","/v1/audio/translations"):
        return "multipart"
    if route["Path"] in ("/v1/videos", "/v1/images/edits"):
        return "json|multipart"
    return "待逐个解码确认" if route["Plugin"] else "json"


def emit(out, reference, candidate):
    local = sorted((r["Method"],r["Path"],r["Gate"]) for r in candidate["routes"])
    providers = {normalize(name): name for name in candidate["providers"]}
    actions = (ROOT/"core/internal/task/mj.go").read_text().split("var mjActions =",1)[1].split("\n}",1)[0]
    actions = set(re.findall(r'"([\w-]+)"\s*:\s*true', actions))
    routes = []
    for r in reference["routes"]:
        target, state, note, gate = comparison(local, r, actions)
        name = r["Action"] or r["Decode"] or r["Render"] or r["Handler"]
        routes.append((r["Plugin"] or "host",r["Method"],r["Path"],name,
                       operation_kind(r),",".join(r["Models"] or []),target,state,note,gate, "TestE05Inventory" if target in CHECKS and not r["Plugin"] else ""))
    dump(out/"routes.tsv",["来源","方法","公开路径","操作或处理器","输入","模型限制","本地入口","状态","依据","需启用入口","候选回归用例"],routes)
    table=[]
    for number, label in reference["types"].items():
        drv = reference["drivers"][number]
        mapped, state = driver_mapping(providers, label, drv)
        table.append((int(number), label, mapped, state, drv["adapter"], drv["api"],
                      "显式" if drv["explicit"] else "其他", drv["plugin"]))
    dump(out/"drivers.tsv",["类型","参考驱动","本地候选","状态","参考通用适配器","API 类型","映射来源","数字平台任务插件"],table)
    model_table, plugins, modes = [], [], []
    for name,p in reference["plugins"].items():
        mapped = plugin_mapping(providers, name)
        count=sum(r["Plugin"]==name for r in reference["routes"])
        plugins.append((name,p["version"],count,len(p["models"] or []),mapped,
                        "驱动" if p["protocols"] or count else "请求处理插件"))
        for item in p["models"] or []:
            model_table.append((name,item,mapped,"未测","需按组织、账号和模型逐项取证"))
        for claim in p["protocols"] or []:
            proto = next(r for r in reference["protocols"] if r["Name"]==claim["name"])
            for op in proto["Operations"]:
                claims = claim.get("supports",[])
                supports = ",".join(m["Name"] for m in op["Modes"] or []
                                    if not claims or m["Name"] in claims)
                for method in op["Methods"]:
                    modes.append((name,proto["Name"],op["Name"],method,op["Path"],
                                  "|".join(op["BodyKinds"]),supports,"未测"))
    dump(out/"plugins.tsv",["插件","版本","路由数","声明模型数","候选驱动","类型"],plugins)
    dump(out/"models.tsv",["插件","模型","候选驱动","状态","备注"],model_table)
    dump(out/"host-protocols.tsv",["插件","协议","操作","方法","路径","输入","模式","状态"],modes)
    dump(out/"local.tsv",["方法","本地路由","需要启用的额外入口"],local)
    print(f"registrations={len(routes)}, plugins={len(plugins)}, models={len(model_table)}, protocol operations={len(modes)}")


def main():
    parser=argparse.ArgumentParser()
    parser.add_argument("new_api",type=Path)
    parser.add_argument("out",type=Path)
    parser.add_argument("--new-go",default="go")
    args=parser.parse_args()
    ref=args.new_api.resolve()
    head=subprocess.check_output(["git","rev-parse","HEAD"],cwd=ref,text=True).strip()
    if head!=PIN:
        parser.error("unexpected New API revision")
    subprocess.run(["git","diff","--quiet","HEAD","--"],cwd=ref,check=True)
    out=args.out.resolve()
    out.mkdir(exist_ok=False,parents=True)
    src=collection(ref,"newapi",out,args.new_go)
    dst=collection(ROOT,"laiai",out,"go")
    emit(out,src,dst)
    hashes={p.name:hashlib.sha256(p.read_bytes()).hexdigest()
            for p in sorted(out.iterdir()) if p.is_file()}
    stamp={"reference":head,"candidate":subprocess.check_output(["git","rev-parse","HEAD"],cwd=ROOT,text=True).strip(),
           "dirty":bool(subprocess.check_output(["git","status","--porcelain","--untracked-files=normal"],cwd=ROOT)),"files":hashes}
    (out/"manifest.json").write_text(json.dumps(stamp,indent=2)+"\n")


if __name__=="__main__":
    main()
