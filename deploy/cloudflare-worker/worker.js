// RSSH Cloudflare Edge Broker & Blind Binary Relay
// Compatible with Cloudflare Workers Free Plan (Durable Objects + WebSocket Hibernation)
// Zero idle CPU billing while agents wait 24/7; blind end-to-end encrypted binary piping.

export default {
  async fetch(request, env) {
    const url = new URL(request.url);

    if (url.pathname === "/health") {
      return new Response("OK", { status: 200 });
    }

    // Route each target Device ID (normalized 9 digits or alias) to its own dedicated Durable Object!
    // This horizontally scales across devices while keeping host + dialing clients co-located in memory.
    const rawId = (url.searchParams.get("id") || "").replace(/[^a-zA-Z0-9]/g, "").toLowerCase();
    if (!rawId) {
      return new Response("Missing ?id=<device_id>", { status: 400 });
    }

    // Optional cluster token protection (set RSSH_NET_TOKEN secret in Cloudflare if desired)
    if (env.RSSH_NET_TOKEN) {
      const token = request.headers.get("X-Rssh-Token") || url.searchParams.get("token") || "";
      if (token !== env.RSSH_NET_TOKEN) {
        return new Response("Forbidden", { status: 403 });
      }
    }

    const id = env.RSSH_BROKER.idFromName("dev:" + rawId);
    const stub = env.RSSH_BROKER.get(id);
    return stub.fetch(request);
  },
};

export class RsshBroker {
  constructor(ctx, env) {
    this.ctx = ctx;
    this.env = env;
    // Configure automatic protocol-level WebSocket ping/pong response without waking the DO from hibernation!
    this.ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair("PING", "PONG"));
  }

  async fetch(request) {
    const url = new URL(request.url);
    if (request.headers.get("Upgrade") !== "websocket") {
      return new Response("Expected WebSocket Upgrade", { status: 426 });
    }

    const role = url.searchParams.get("role") || "client"; // "host" | "client" | "pipe"
    const sid = url.searchParams.get("sid") || crypto.randomUUID();
    const lan = url.searchParams.get("lan") || "";

    const pair = new WebSocketPair();
    const [clientSide, serverSide] = Object.values(pair);

    if (role === "host") {
      // Close any stale host control sockets
      for (const old of this.ctx.getWebSockets("role:host")) {
        try { old.close(1000, "replaced"); } catch (_) {}
      }
      this.ctx.acceptWebSocket(serverSide, ["role:host"]);
      serverSide.serializeAttachment({ role: "host", lan });
      return new Response(null, { status: 101, webSocket: clientSide });
    }

    if (role === "client") {
      const hosts = this.ctx.getWebSockets("role:host");
      if (hosts.length === 0) {
        return new Response("Host device offline", { status: 404 });
      }
      const hostWs = hosts[0];
      const hostMeta = hostWs.deserializeAttachment() || {};

      this.ctx.acceptWebSocket(serverSide, ["role:client", "sid:" + sid]);
      serverSide.serializeAttachment({ role: "client", sid, paired: false });

      // Wake host control socket to open a dedicated binary pipe for `sid`
      hostWs.send(JSON.stringify({
        type: "DIAL",
        sid,
        clientLan: lan,
      }));

      // Inform client of host's LAN candidates (for <1ms LAN direct jump) while pipe connects
      serverSide.send(JSON.stringify({
        type: "RINGING",
        sid,
        hostLan: hostMeta.lan || "",
      }));

      return new Response(null, { status: 101, webSocket: clientSide });
    }

    if (role === "pipe") {
      // Host opens a dedicated binary data WebSocket for session `sid`
      const clients = this.ctx.getWebSockets("sid:" + sid);
      const clientWs = clients.find((w) => (w.deserializeAttachment() || {}).role === "client");
      if (!clientWs) {
        return new Response("Session expired", { status: 410 });
      }

      this.ctx.acceptWebSocket(serverSide, ["role:pipe", "sid:" + sid]);
      serverSide.serializeAttachment({ role: "pipe", sid, paired: true });

      const cMeta = clientWs.deserializeAttachment() || {};
      cMeta.paired = true;
      clientWs.serializeAttachment(cMeta);

      // Signal client that raw binary E2EE piping has started!
      clientWs.send(JSON.stringify({ type: "READY", sid }));
      return new Response(null, { status: 101, webSocket: clientSide });
    }

    return new Response("Invalid role", { status: 400 });
  }

  async webSocketMessage(ws, message) {
    const meta = ws.deserializeAttachment() || {};
    if (meta.role === "host") {
      // Control channel keepalive / metadata updates
      return;
    }

    if (!meta.sid) return;
    const peers = this.ctx.getWebSockets("sid:" + meta.sid);
    for (const peer of peers) {
      if (peer !== ws) {
        try {
          peer.send(message);
        } catch (_) {
          try { ws.close(1011, "peer send error"); } catch (_) {}
        }
      }
    }
  }

  async webSocketClose(ws, code, reason) {
    const meta = ws.deserializeAttachment() || {};
    if (meta.sid) {
      for (const peer of this.ctx.getWebSockets("sid:" + meta.sid)) {
        if (peer !== ws) {
          try { peer.close(1000, "peer closed"); } catch (_) {}
        }
      }
    }
  }

  async webSocketError(ws) {
    await this.webSocketClose(ws, 1011, "error");
  }
}
