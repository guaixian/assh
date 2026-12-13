#!/usr/bin/env python3
"""TLS expiry plugin for assh.

assh speaks newline-delimited JSON-RPC on stdin/stdout. This example uses only
the Python standard library so it runs anywhere Python 3 is installed:

    initialize  -> {"ok": true}
    tools/call  -> {"content": "...", "data": {...}}
    shutdown    -> exit

Install by copying this directory into ~/.assh/plugins/tls-expiry/.
"""

import datetime
import json
import socket
import ssl
import sys


def _name(seq):
    parts = []
    for item in seq or []:
        for key, value in item:
            if key in ("commonName", "organizationName"):
                parts.append(value)
    return ", ".join(parts) or "unknown"


def tls_expiry(host, port=443, sni=None):
    ctx = ssl.create_default_context()
    with socket.create_connection((host, port), timeout=8) as sock:
        with ctx.wrap_socket(sock, server_hostname=sni or host) as tls:
            cert = tls.getpeercert()
            not_after = cert.get("notAfter", "")
            expiry = datetime.datetime.strptime(not_after, "%b %d %H:%M:%S %Y %Z").replace(
                tzinfo=datetime.timezone.utc
            )
            now = datetime.datetime.now(datetime.timezone.utc)
            days = (expiry - now).days
            data = {
                "host": host,
                "port": port,
                "subject": _name(cert.get("subject")),
                "issuer": _name(cert.get("issuer")),
                "notBefore": cert.get("notBefore"),
                "notAfter": not_after,
                "daysRemaining": days,
                "expired": days < 0,
                "tlsVersion": tls.version(),
            }
            verdict = "已过期" if days < 0 else ("即将到期" if days < 30 else "正常")
            content = (
                f"{host}:{port}  {verdict}\n"
                f"  颁发者: {data['issuer']}\n"
                f"  域名:   {data['subject']}\n"
                f"  到期:   {not_after}（剩余 {days} 天）\n"
                f"  协议:   {data['tlsVersion']}"
            )
            return {"content": content, "data": data}


def handle(req: dict) -> dict:
    method = req.get("method")
    rid = req.get("id")
    if method == "initialize":
        return {"jsonrpc": "2.0", "id": rid, "result": {"ok": True, "protocolVersion": "1"}}
    if method == "shutdown":
        return {"jsonrpc": "2.0", "id": rid, "result": {"ok": True}}
    if method == "tools/call":
        params = req.get("params") or {}
        if params.get("name") != "tls_expiry":
            return {"jsonrpc": "2.0", "id": rid, "error": {"code": -32601, "message": "unknown tool"}}
        args = params.get("arguments") or {}
        try:
            host = str(args.get("host") or "").strip()
            if not host:
                raise ValueError("host is required")
            port = int(args.get("port") or 443)
            result = tls_expiry(host, port, args.get("sni"))
            return {"jsonrpc": "2.0", "id": rid, "result": result}
        except Exception as exc:  # surface a readable error to assh
            return {"jsonrpc": "2.0", "id": rid, "error": {"code": -32000, "message": str(exc)}}
    return {"jsonrpc": "2.0", "id": rid, "error": {"code": -32601, "message": "unknown method"}}


def main() -> None:
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
        except json.JSONDecodeError:
            continue
        resp = handle(req)
        sys.stdout.write(json.dumps(resp, ensure_ascii=False) + "\n")
        sys.stdout.flush()
        if req.get("method") == "shutdown":
            return


if __name__ == "__main__":
    main()
