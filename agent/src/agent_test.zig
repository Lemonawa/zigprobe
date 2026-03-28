const std = @import("std");

const config = @import("config.zig");
const protocol = @import("protocol.zig");
const modules = @import("modules.zig");
const terminal_bridge = @import("modules/terminal_bridge.zig");
const transport = @import("transport.zig");

test "loads agent config from json" {
    const json =
        \\{
        \\  "host_ws_url": "ws://localhost:8080/ws/agent",
        \\  "agent_id": "agent-001",
        \\  "token": "secret",
        \\  "heartbeat_interval": 15,
        \\  "enabled_modules": ["host_info", "system_health"],
        \\  "site_probe_concurrency": 4,
        \\  "task_exec_policy": "whitelist",
        \\  "terminal_enabled": true
        \\}
    ;

    var parsed = try config.loadFromJson(std.testing.allocator, json);
    defer parsed.deinit(std.testing.allocator);

    try std.testing.expectEqualStrings("ws://localhost:8080/ws/agent", parsed.host_ws_url);
    try std.testing.expectEqualStrings("agent-001", parsed.agent_id);
    try std.testing.expectEqualStrings("secret", parsed.token);
    try std.testing.expectEqual(@as(u32, 15), parsed.heartbeat_interval);
    try std.testing.expectEqual(@as(u32, 4), parsed.site_probe_concurrency);
    try std.testing.expectEqualStrings("whitelist", parsed.task_exec_policy);
    try std.testing.expect(parsed.terminal_enabled);
    try std.testing.expectEqual(@as(usize, 2), parsed.enabled_modules.len);
}

test "encodes and decodes envelope" {
    var payload = try std.json.parseFromSlice(std.json.Value, std.testing.allocator, "{\"module\":\"system_health\"}", .{});
    defer payload.deinit();

    const envelope = protocol.Envelope{
        .type = "telemetry",
        .version = "v1",
        .agent_id = "agent-001",
        .session_id = "sess-001",
        .seq = 7,
        .payload = payload.value,
    };

    var buffer: [512]u8 = undefined;
    const encoded = try protocol.encodeEnvelope(&buffer, envelope);
    const decoded = try protocol.decodeEnvelope(std.testing.allocator, encoded);
    defer decoded.deinit();

    try std.testing.expectEqualStrings(envelope.type, decoded.value.type);
    try std.testing.expectEqualStrings(envelope.agent_id, decoded.value.agent_id);
    try std.testing.expectEqualStrings("system_health", decoded.value.payload.object.get("module").?.string);
}

test "module registry exposes built in modules" {
    var registry = modules.ModuleRegistry.init();
    try registry.registerBuiltins();

    try std.testing.expect(registry.has("host_info"));
    try std.testing.expect(registry.has("system_health"));
    try std.testing.expect(registry.has("task_executor"));
    try std.testing.expect(registry.has("terminal_bridge"));
}

test "parses websocket target" {
    const target = try transport.parseWsUrl("ws://localhost:8080/ws/agent");
    try std.testing.expectEqualStrings("localhost", target.host);
    try std.testing.expectEqual(@as(u16, 8080), target.port);
    try std.testing.expectEqualStrings("/ws/agent", target.path);
}

test "encodes masked text frame" {
    var buffer: [64]u8 = undefined;
    const frame = try transport.encodeMaskedTextFrame(&buffer, "ping");

    try std.testing.expect(frame.len > 6);
    try std.testing.expectEqual(@as(u8, 0x81), frame[0]);
    try std.testing.expect((frame[1] & 0x80) == 0x80);
    try std.testing.expectEqual(@as(u8, 4), frame[1] & 0x7f);
}

test "encodes extended masked text frame" {
    const payload = "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx";
    var buffer: [256]u8 = undefined;
    const frame = try transport.encodeMaskedTextFrame(&buffer, payload);

    try std.testing.expectEqual(@as(u8, 0x81), frame[0]);
    try std.testing.expectEqual(@as(u8, 126), frame[1] & 0x7f);
    try std.testing.expectEqual(@as(u8, 0), frame[2]);
    try std.testing.expectEqual(@as(u8, payload.len), frame[3]);
}

test "decodes server text frame" {
    const frame = "{\"type\":\"auth_result\",\"payload\":{\"ok\":true}}";
    var bytes: [128]u8 = undefined;
    bytes[0] = 0x81;
    bytes[1] = @as(u8, frame.len);
    @memcpy(bytes[2 .. 2 + frame.len], frame);
    const payload = try transport.decodeServerTextFrame(std.testing.allocator, bytes[0 .. 2 + frame.len]);
    defer std.testing.allocator.free(payload);

    try std.testing.expectEqualStrings(frame, payload);
}

test "terminal bridge executes allowed command" {
    var bridge = terminal_bridge.TerminalBridge.init(true);
    var session = try bridge.open(std.testing.allocator, "term-1");
    defer session.deinit(std.testing.allocator);

    const output = try bridge.input(std.testing.allocator, &session, "echo hello");
    defer std.testing.allocator.free(output);

    try std.testing.expect(std.mem.indexOf(u8, output, "hello") != null);
}

test "terminal bridge rejects forbidden command" {
    var bridge = terminal_bridge.TerminalBridge.init(true);
    var session = try bridge.open(std.testing.allocator, "term-2");
    defer session.deinit(std.testing.allocator);

    const output = try bridge.input(std.testing.allocator, &session, "rm -rf /tmp/nope");
    defer std.testing.allocator.free(output);

    try std.testing.expect(std.mem.indexOf(u8, output, "forbidden") != null);
}

test "terminal bridge preserves shell state across inputs" {
    var bridge = terminal_bridge.TerminalBridge.init(true);
    var session = try bridge.open(std.testing.allocator, "term-3");
    defer session.deinit(std.testing.allocator);

    const first = try bridge.input(std.testing.allocator, &session, "export ZIGPROBE_STATE=hello");
    defer std.testing.allocator.free(first);

    const second = try bridge.input(std.testing.allocator, &session, "printf %s \"$ZIGPROBE_STATE\"");
    defer std.testing.allocator.free(second);

    try std.testing.expect(std.mem.indexOf(u8, second, "hello") != null);
}
