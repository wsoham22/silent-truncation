"""Scripted OpenAI-compatible streaming server for the section-02 validation.

Not part of the product. It exists to answer one question before any Go is
written: what does a client hand back when a stream breaks partway?

Fault is chosen per request with the X-Fault header (X-Fault-After = chunks
sent before the fault, default 5):

  none       healthy stream: content chunks, finish_reason=stop, [DONE]
  fin        F01  chunked body, then abrupt close mid-body (no 0-length chunk)
  eof        F01' no chunked encoding, Connection: close, close after N chunks
  clean      F02  chunked body ended politely after N chunks; no finish_reason, no [DONE]
  nodone     F04  every chunk incl. finish_reason=stop, but no [DONE]
  badjson    F06  one frame carries truncated JSON, then the stream continues
  tool       F07  tool-call arguments cut mid-JSON, chunked body ended politely
"""

import json
import socket
import socketserver
import sys
import time

WORDS = [f"{n}," for n in ("one two three four five six seven eight nine ten eleven "
                           "twelve thirteen fourteen fifteen sixteen seventeen eighteen "
                           "nineteen twenty").split()]


def chunk(delta, finish=None):
    return {
        "id": "chatcmpl-validate",
        "object": "chat.completion.chunk",
        "created": 0,
        "model": "local",
        "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
    }


def frame(obj):
    return b"data: " + json.dumps(obj).encode() + b"\n\n"


class Handler(socketserver.StreamRequestHandler):
    def handle(self):
        headers = {}
        line = self.rfile.readline()
        if not line:
            return
        while True:
            h = self.rfile.readline()
            if h in (b"\r\n", b"\n", b""):
                break
            k, _, v = h.decode().partition(":")
            headers[k.strip().lower()] = v.strip()
        length = int(headers.get("content-length", 0))
        if length:
            self.rfile.read(length)

        fault = headers.get("x-fault", "none")
        after = int(headers.get("x-fault-after", 5))
        chunked = fault != "eof"

        head = ["HTTP/1.1 200 OK", "Content-Type: text/event-stream", "Cache-Control: no-cache"]
        head.append("Transfer-Encoding: chunked" if chunked else "Connection: close")
        self.wfile.write(("\r\n".join(head) + "\r\n\r\n").encode())

        def send(data):
            if chunked:
                self.wfile.write(f"{len(data):x}\r\n".encode() + data + b"\r\n")
            else:
                self.wfile.write(data)
            self.wfile.flush()
            time.sleep(0.02)

        def end_body():
            if chunked:
                self.wfile.write(b"0\r\n\r\n")
                self.wfile.flush()

        def hard_close():
            self.wfile.flush()
            self.connection.shutdown(socket.SHUT_RDWR)
            self.connection.close()

        send(frame(chunk({"role": "assistant", "content": ""})))

        if fault == "tool":
            send(frame(chunk({"tool_calls": [{"index": 0, "id": "call_1", "type": "function",
                                              "function": {"name": "transfer_funds", "arguments": ""}}]})))
            for piece in ['{"to": "acct_', '42", "amo']:  # severed mid-JSON
                send(frame(chunk({"tool_calls": [{"index": 0, "function": {"arguments": piece}}]})))
            end_body()
            return

        for i, w in enumerate(WORDS):
            if i == after:
                if fault in ("fin", "eof"):
                    hard_close()
                    return
                if fault == "clean":
                    end_body()
                    return
                if fault == "badjson":
                    send(b'data: {"id":"chatcmpl-validate","choices":[{"delta":{"cont\n\n')
            send(frame(chunk({"content": " " + w})))

        send(frame(chunk({}, finish="stop")))
        if fault != "nodone":
            send(b"data: [DONE]\n\n")
        end_body()


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True


if __name__ == "__main__":
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 8090
    with Server(("127.0.0.1", port), Handler) as s:
        print(f"fake upstream on :{port}", flush=True)
        s.serve_forever()
