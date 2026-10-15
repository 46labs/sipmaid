# Healthy when OPTIONS to 127.0.0.1:PORT over UDP gets a 200.
import socket
import sys

port = int(sys.argv[1])
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.settimeout(1)
s.bind(("127.0.0.1", 0))
lport = s.getsockname()[1]
s.sendto(
    (
        f"OPTIONS sip:healthcheck@127.0.0.1:{port} SIP/2.0\r\n"
        f"Via: SIP/2.0/UDP 127.0.0.1:{lport};branch=z9hG4bK-hc{lport}\r\n"
        "Max-Forwards: 70\r\n"
        f"From: <sip:healthcheck@127.0.0.1>;tag=hc{lport}\r\n"
        f"To: <sip:healthcheck@127.0.0.1:{port}>\r\n"
        f"Call-ID: hc{lport}@127.0.0.1\r\n"
        "CSeq: 1 OPTIONS\r\n"
        "Content-Length: 0\r\n\r\n"
    ).encode(),
    ("127.0.0.1", port),
)
sys.exit(0 if s.recv(65535).startswith(b"SIP/2.0 200") else 1)
