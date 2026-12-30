"""The Rust integration test supplies real client configs over pipes.
Only test children trust the ephemeral CA. No system certificate or network changes.
"""
from base64 import b64encode
from contextlib import contextmanager, ExitStack
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import quote
import json
import socket
import socketserver
import struct
import subprocess
import sys
import tempfile
import threading
import time
import psutil

from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization as ser
from cryptography.hazmat.primitives.asymmetric import ec, x25519

RUNTIME = Path(sys.argv[1])
HOST = "127.0.0.1"
DOMAIN = "isolated.invalid"
UUID = "38d247a8-4ca2-4e6e-a697-e885762f5096"
PASS = "test-pass"
PAYLOAD = b"rain-loopback-confirmed"


class Echo(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.send_header("Content-Length", str(len(PAYLOAD)))
        self.end_headers()
        self.wfile.write(PAYLOAD)

    def log_message(self, *args):
        pass


def certificates():
    def issue(name, ca=None, authority=None):
        key = ec.generate_private_key(ec.SECP256R1())
        now = datetime.now(timezone.utc)
        subject = x509.Name([x509.NameAttribute(x509.NameOID.COMMON_NAME, name)])
        cert = (x509.CertificateBuilder().subject_name(subject)
                .issuer_name(ca.subject if ca else subject).public_key(key.public_key())
                .serial_number(x509.random_serial_number()).not_valid_before(now-timedelta(hours=1))
                .not_valid_after(now+timedelta(days=1))
                .add_extension(x509.BasicConstraints(ca=not ca, path_length=None), True)
                .add_extension(x509.SubjectAlternativeName([x509.DNSName(name)]), False)
                .sign(authority or key, hashes.SHA256()))
        return cert, key
    ca, issuer = issue("Rain ephemeral loopback")
    cert, key = issue(DOMAIN, ca, issuer)
    pem = ser.Encoding.PEM
    return (ca.public_bytes(pem).decode(), cert.public_bytes(pem).decode(),
            key.private_bytes(pem, ser.PrivateFormat.PKCS8, ser.NoEncryption()).decode())


@contextmanager
def core(engine, config, work):
    args = {"xray": ["run", "-config", "stdin:"], "sing-box": ["run", "-c", "stdin"]}[engine]
    with tempfile.TemporaryFile() as log:
        proc = subprocess.Popen([RUNTIME / (engine+".exe"), *args], cwd=work, stdin=subprocess.PIPE,
                                stdout=log, stderr=log, creationflags=subprocess.CREATE_NO_WINDOW)
        try:
            proc.stdin.write(json.dumps(config).encode())
            proc.stdin.close()
            yield proc
        finally:
            if proc.poll() is None:
                proc.kill()
            proc.wait(timeout=5)
            if sys.exc_info()[0]:
                log.seek(0)
                for line in log.read().decode(errors="replace").splitlines()[-5:]:
                    if not any(x in line.lower() for x in ["private", "key", "password", "secret", "gateway", "interface"]):
                        print(engine, line[:300], file=sys.stderr)


class Answer(socketserver.BaseRequestHandler):
    def handle(self):
        data, sock=self.request
        end=data.find(b"\x00",12)+5
        if end<17 or end>len(data):
            return
        # Reply locally only to the isolated on-tunnel test hostname.
        if data[12:end-4] != b"\x04rain\x07invalid\x00":
            return
        ipv4=data[end-4:end-2]==b"\x00\x01"
        response=data[:2]+struct.pack("!5H",0x8180,1,int(ipv4),0,0)+data[12:end]
        if ipv4:
            response+=struct.pack("!HHHIH4s",0xc00c,1,1,120,4,socket.inet_aton("10.47.0.1"))
        sock.sendto(response,self.client_address)


def wg(port, dest, dns_port):
    client, server = (x25519.X25519PrivateKey.generate() for _ in range(2))
    def encode(raw):
        return b64encode(raw).decode()
    def public(k):
        return encode(k.public_key().public_bytes_raw())
    def private(k):
        return encode(k.private_bytes_raw())
    link = (f"wg://{quote(private(client),safe='')}@{HOST}:{port}?address=10.47.0.2/32"
            f"&publickey={quote(public(server),safe='')}&allowedips=10.47.0.1/32&keepalive=10&dns=10.47.0.1")
    settings = {"secretKey":private(server), "noKernelTun": True,
                "peers":[{"publicKey":public(client), "allowedIPs":["10.47.0.2/32"]}]}
    inbound = {"listen": HOST,"port":port,"protocol":"wireguard","settings":settings}
    route = {"redirect":f"{HOST}:{dest}","finalRules":[{"action":"allow","ip":["127.0.0.1/32"],"port":dest}]}
    dns_route={"redirect":f"{HOST}:{dns_port}","finalRules":[{"action":"allow","ip":["127.0.0.1/32"],"port":dns_port}]}
    rules=[{"type":"field","port":53,"network":"udp","outboundTag":"resolver"}]
    return link, "xray", {"inbounds":[inbound], "outbounds":[{"protocol":"freedom","settings":route},
        {"tag":"resolver","protocol":"freedom","settings":dns_route}],"routing":{"rules":rules}}


def tls_server(proto, port, certificate, key):
    cred = {"password":PASS}
    server = {"type":proto,"listen":HOST,"listen_port":port,"users":[cred],
              "tls":{"enabled":True,"certificate":certificate,"key":key}}
    auth = PASS
    query = ""
    scheme = proto
    if proto == "tuic":
        cred["uuid"] = UUID
        auth = f"{UUID}:{PASS}"
        server["tls"]["alpn"] = ["h3"]
        query = "&alpn=h3&congestion_control=cubic&udp_relay_mode=native"
    elif proto == "http":
        scheme = "https"
        cred["username"] = "local"
        auth = "local:" + PASS
    elif proto == "hysteria2":
        server["tls"]["alpn"] = ["h3"]
        query = "&alpn=h3"
    link = f"{scheme}://{auth}@{HOST}:{port}?sni={DOMAIN}{query}"
    return link, "sing-box", {"inbounds":[server],"outbounds":[{"type":"direct"}]}


def trust(engine, cfg, ca, leaf):
    if engine == "xray":
        tls = cfg["outbounds"][0]["streamSettings"]["tlsSettings"]
        assert not tls["allowInsecure"]
        tls["certificates"] = [{"usage":"verify", "certificate":ca.splitlines()}]
    elif engine == "sing-box":
        tls = cfg["outbounds"][0]["tls"]
        assert not tls["insecure"]
        tls["certificate"] = ca
    else:
        assert not cfg["proxies"][0]["skip-cert-verify"]
        # Pin exactly the ephemeral test peer in this test process only.
        cert = x509.load_pem_x509_certificate(leaf.encode())
        cfg["proxies"][0]["fingerprint"] = cert.fingerprint(hashes.SHA256()).hex()


def bound(proc, port, udp=False):
    owner=psutil.Process(proc.pid)
    start=time.monotonic()
    while proc.poll() is None:
        for c in owner.net_connections(kind='udp4' if udp else 'tcp4'):
            if c.laddr and c.laddr.port==port and (udp or c.status==psutil.CONN_LISTEN):
                return
        assert time.monotonic()-start<6, 'fixture listener not owned by expected process'
        time.sleep(.025)
    raise AssertionError('fixture process exited before binding')


def get(http, host, dest):
    data = b""
    with socket.create_connection((HOST,http),timeout=4) as s:
        s.sendall(f"GET http://{host}:{dest}/ HTTP/1.1\r\nHost: {host}:{dest}\r\nConnection: close\r\n\r\n".encode())
        while PAYLOAD not in data and len(data)<65536:
            chunk = s.recv(8192)
            if not chunk:
                break
            data += chunk
    if PAYLOAD not in data and host==HOST:
        print('loopback failed: status',data[:12], 'bytes',len(data),file=sys.stderr,flush=True)
    return PAYLOAD in data


def run(proto, dest, dns_port, ca, certificate, key, *, silent=None):
    with ExitStack() as stack:
        def reserve(udp=False):
            sock = stack.enter_context(socket.socket(type=socket.SOCK_DGRAM if udp else socket.SOCK_STREAM))
            sock.bind((HOST, 0))
            return sock.getsockname()[1]
        http = reserve()
        for attempt in range(32):
            socks = reserve(bool(attempt % 2))
            second = stack.enter_context(socket.socket(type=socket.SOCK_STREAM if attempt % 2 else socket.SOCK_DGRAM))
            try:
                second.bind((HOST, socks))
                break
            except OSError:
                continue
        else:
            raise AssertionError('no TCP+UDP SOCKS slot')
        ports = [http, socks, reserve(), reserve()]
        port = reserve(proto in ("wireguard", "tuic", "hysteria2"))
        link, engine, cfg = wg(port,dest,dns_port) if proto=="wireguard" else tls_server(proto,port,certificate,key)
        if silent is not None:
            # Only the port advertised by mport reaches our fixture. The base
            # address stays bound but silent so using it cannot pass this test.
            pin = x509.load_pem_x509_certificate(certificate.encode()).fingerprint(hashes.SHA256()).hex()
            link = link.replace(f":{port}?", f":{silent.getsockname()[1]}?") + f"&mport={port}&pinSHA256={pin}"
        print(json.dumps([link,ports]),flush=True)
        configs = json.loads(input())
    passed=0
    with tempfile.TemporaryDirectory(prefix="rain-fixture-") as tmp, core(engine,cfg,tmp) as server:
        bound(server,port,proto in ('wireguard','tuic','hysteria2'))
        assert server.poll() is None, f"{proto} server rejected fixture"
        for name, config in configs.items():
            if silent is not None:
                assert name == "xray"
                tls = config["outbounds"][0]["streamSettings"]["tlsSettings"]
                assert not tls["allowInsecure"] and tls["pinnedPeerCertSha256"] == pin
            elif proto != "wireguard":
                trust(name,config,ca,certificate)
            with core(name,config,tmp) as client:
                for listen in ports:
                    bound(client,listen)
                if proto=="wireguard":
                    # An explicit /32 peer must work through the public entry.
                    # Force the negative case through the peer, never onto the LAN.
                    assert get(http,"10.47.0.1",dest), f"{name} allowed target failed"
                    assert get(http,"rain.invalid",dest), f"{name} remote DNS resolution failed"
                    try:
                        blocked=not get(ports[2],"10.47.0.3",dest)
                    except OSError:
                        blocked=True
                    assert blocked, f"{name} allowed forbidden address"
                    assert get(ports[2],"10.47.0.1",dest), "peer died during negative test"
                else:
                    assert get(ports[2],HOST,dest), f"{name} {proto} failed"
                passed+=1
            print(proto, name, "transfer OK", file=sys.stderr, flush=True)
    return passed


if __name__ == "__main__":
    certs=certificates()
    with ThreadingHTTPServer((HOST,0),Echo) as web, socketserver.UDPServer((HOST,0),Answer) as dns:
        dns_worker=threading.Thread(target=dns.serve_forever,daemon=True)
        dns_worker.start()
        worker=threading.Thread(target=web.serve_forever,daemon=True)
        worker.start()
        try:
            total=sum(run(p,web.server_port,dns.server_address[1],*certs) for p in ("wireguard", "tuic", "http", "trojan", "hysteria2"))
            assert total==9
            with socket.socket(type=socket.SOCK_DGRAM) as silent:
                silent.bind((HOST, 0))
                assert run("hysteria2", web.server_port, 0, *certs, silent=silent) == 1
        finally:
            dns.shutdown()
            dns_worker.join()
            web.shutdown()
            worker.join()
