const std = @import("std");

pub const Envelope = struct {
    type: []const u8,
    version: []const u8,
    agent_id: []const u8,
    session_id: []const u8,
    timestamp: []const u8 = "",
    seq: u64,
    payload: std.json.Value,
};

pub fn encodeEnvelope(buffer: []u8, envelope: Envelope) ![]const u8 {
    var writer = std.Io.Writer.fixed(buffer);
    var stringify: std.json.Stringify = .{
        .writer = &writer,
        .options = .{ .whitespace = .minified },
    };

    try stringify.beginObject();
    try stringify.objectField("type");
    try stringify.write(envelope.type);
    try stringify.objectField("version");
    try stringify.write(envelope.version);
    try stringify.objectField("agent_id");
    try stringify.write(envelope.agent_id);
    try stringify.objectField("session_id");
    try stringify.write(envelope.session_id);
    try stringify.objectField("timestamp");
    try stringify.write(envelope.timestamp);
    try stringify.objectField("seq");
    try stringify.write(envelope.seq);
    try stringify.objectField("payload");
    try stringify.write(envelope.payload);
    try stringify.endObject();
    return writer.buffered();
}

pub fn decodeEnvelope(allocator: std.mem.Allocator, encoded: []const u8) !std.json.Parsed(Envelope) {
    return std.json.parseFromSlice(Envelope, allocator, encoded, .{
        .ignore_unknown_fields = true,
    });
}
