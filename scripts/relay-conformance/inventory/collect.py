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


def comparison(local, route, actions):
    path, owner = route["Path"], route["Plugin"]
    if PLACEHOLDER in route["Handler"]:
        return "", "不参与", "上游明确占位"
    if path.startswith("/pg/"):
        return "", "不参与", "内部体验入口"
    method = route["Method"]
    candidates = [p for m,p in local if m == method and match(p, path)]
    if not candidates:
        return "", "未支持", "未找到相同公开入口，不能由其他路径推定迁移兼容"
    preferred = max(candidates, key=lambda p: (p == path, -p.count("*"), len(p)))
    if preferred == "/mj/submit/:action" and path.rsplit("/",1)[1] not in actions:
        return preferred, "未支持", "动作不在白名单"
    if preferred in CHECKS and not owner:
        return preferred, "条件支持", "TestE05Inventory 仅覆盖声明的本地合成样本"
    return preferred, "未测", "有路径，待验证完整的请求格式、驱动及结果"


def operation_kind(route):
    if route["Method"] in ("GET", "HEAD", "DELETE"):
        return "upgrade" if route["Path"] in ("/v1/responses","/v1/realtime") else "none"
    if route["Path"] in ("/v1/audio/transcriptions","/v1/audio/translations"):
        return "multipart"
    if route["Path"] in ("/v1/videos", "/v1/images/edits"):
        return "json|multipart"
    return "待逐个解码确认" if route["Plugin"] else "json"


def emit(out, reference, candidate):
    local = sorted((r["Method"],r["Path"]) for r in candidate["routes"])
    providers = {normalize(name): name for name in candidate["providers"]}
    actions = (ROOT/"core/internal/task/mj.go").read_text().split("var mjActions =",1)[1].split("\n}",1)[0]
    actions = set(re.findall(r'"([\w-]+)"\s*:\s*true', actions))
    routes = []
    for r in reference["routes"]:
        target, state, note = comparison(local, r, actions)
        name = r["Action"] or r["Decode"] or r["Render"] or r["Handler"]
        routes.append((r["Plugin"] or "host",r["Method"],r["Path"],name,
                       operation_kind(r),",".join(r["Models"] or []),target,state,note))
    dump(out/"routes.tsv",["来源","方法","公开路径","操作或处理器","输入","模型限制","本地入口","状态","依据"],routes)
    table=[]
    for number, label in reference["types"].items():
        key = normalize(label)
        mapped = providers.get(key) or providers.get(normalize(PROVIDERS.get(key,"")),"")
        table.append((int(number),label,mapped,"待验证协议" if mapped else "未映射"))
    dump(out/"drivers.tsv",["类型","参考驱动","本地候选","状态"],table)
    model_table, plugins, modes = [], [], []
    for name,p in reference["plugins"].items():
        key=normalize(name)
        mapped=providers.get(key) or providers.get(normalize(PROVIDERS.get(key,"")),"")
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
    dump(out/"local.tsv",["方法","本地路由"],local)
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
           "dirty":bool(subprocess.run(["git","diff","--quiet","HEAD","--"],cwd=ROOT).returncode),"files":hashes}
    (out/"manifest.json").write_text(json.dumps(stamp,indent=2)+"\n")


if __name__=="__main__":
    main()
