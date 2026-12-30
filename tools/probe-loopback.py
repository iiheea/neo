"""Run against the cargo test executable. Only localhost, no OS trust changes."""
import datetime as dt
import os
from pathlib import Path
import socketserver
import ssl
import subprocess
import sys
import tempfile
import threading

from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import NameOID


def issue(name, ca=None):
    key = ec.generate_private_key(ec.SECP256R1())
    now = dt.datetime.now(dt.timezone.utc)
    subject = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, name)])
    cert = (x509.CertificateBuilder().subject_name(subject)
            .issuer_name(ca[1].subject if ca else subject).public_key(key.public_key())
            .serial_number(x509.random_serial_number()).not_valid_before(now - dt.timedelta(minutes=1))
            .not_valid_after(now + dt.timedelta(hours=1))
            .add_extension(x509.BasicConstraints(ca=not ca, path_length=None), True)
            .add_extension(x509.SubjectAlternativeName([x509.DNSName(name)]), False)
            .sign(ca[0] if ca else key, hashes.SHA256()))
    return key, cert


class LocalEndpoint(socketserver.BaseRequestHandler):
    @staticmethod
    def headers(sock):
        data = bytearray()
        while not data.endswith(b'\r\n\r\n') and len(data) < 8192:
            byte = sock.recv(1)
            if not byte:
                break
            data.extend(byte)
        return data.split(b'\r\n')[0]

    def handle(self):
        sock = self.request
        sock.settimeout(4)
        if not self.headers(sock).startswith(b'CONNECT rain-test.invalid:443 '):
            return
        sock.sendall(b'HTTP/1.1 200 Connection established\r\n\r\n')
        try:
            with self.server.context.wrap_socket(sock, server_side=True) as tls:
                line = self.headers(tls)
                self.server.requests.append(line)
                status = b'200 OK\r\nContent-Length: 16777216'
                if b'/generate_204 ' in line:
                    status = b'204 No Content'
                elif b'/limited ' in line:
                    status = b'429 Too Many Requests'
                tls.sendall(b'HTTP/1.1 ' + status + b'\r\nConnection: close\r\n\r\n')
        except ssl.SSLError:
            # The final test uses the normal client and must reject this CA.
            pass


def main(exe):
    with tempfile.TemporaryDirectory() as d, socketserver.ThreadingTCPServer(('127.0.0.1', 0), LocalEndpoint) as server:
        ca = issue('Rain local test')
        key, cert = issue('rain-test.invalid', ca)
        root = Path(d) / 'root.pem'
        identity = Path(d) / 'server.pem'
        pem = serialization.Encoding.PEM
        root.write_bytes(ca[1].public_bytes(pem))
        identity.write_bytes(cert.public_bytes(pem) + key.private_bytes(
            pem, serialization.PrivateFormat.PKCS8, serialization.NoEncryption()))
        server.context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        server.context.load_cert_chain(identity)
        server.requests = []
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            env = dict(os.environ, RAIN_SERVICE_TEST_CA=str(root), RAIN_SERVICE_TEST_PORT=str(server.server_address[1]))
            result = subprocess.run([exe, '--ignored', '--nocapture', '--exact', 'probes::tests::service_loopback_https'],
                                    capture_output=True, env=env, timeout=30)
            print(result.stdout.decode('utf-8', 'replace'), result.stderr.decode('utf-8', 'replace'))
            result.check_returncode()
            assert len(server.requests) == 13 and all(line.startswith(b'HEAD ') for line in server.requests)
            print('12 reachable, 1 rate-limited, 0 payload bytes, unknown CA rejected')
        finally:
            server.shutdown()


if __name__ == '__main__':
    main(sys.argv[1])
