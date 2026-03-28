const std = @import("std");

pub const WsTarget = struct {
    host: []const u8,
    port: u16,
    path: []const u8,
};

pub const Client = struct {
    stream: std.net.Stream,

    pub fn connect(allocator: std.mem.Allocator, url: []const u8) !Client {
        const target = try parseWsUrl(url);
        const stream = try std.net.tcpConnectToHost(allocator, target.host, target.port);
        errdefer stream.close();

        const key = "dGhlIHNhbXBsZSBub25jZQ==";
        var writer = stream.writer(&.{});
        try writer.interface.print(
            "GET {s} HTTP/1.1\r\nHost: {s}:{d}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: {s}\r\nSec-WebSocket-Version: 13\r\n\r\n",
            .{ target.path, target.host, target.port, key },
        );

        var response_buffer: [1024]u8 = undefined;
        const read_len = try stream.read(&response_buffer);
        const response = response_buffer[0..read_len];
        if (std.mem.indexOf(u8, response, "101 Switching Protocols") == null) {
            return error.WebSocketHandshakeFailed;
        }

        return .{ .stream = stream };
    }

    pub fn close(self: *Client) void {
        self.stream.close();
    }

    pub fn writeText(self: *Client, text: []const u8) !void {
        var buffer: [4096]u8 = undefined;
        const frame = try encodeMaskedTextFrame(&buffer, text);
        try self.stream.writeAll(frame);
    }

    pub fn readTextMessage(self: *Client, allocator: std.mem.Allocator) ![]u8 {
        while (true) {
            const frame = try readFrame(self.stream, allocator);
            if (frame.opcode == .text) {
                return frame.payload;
            }

            allocator.free(frame.payload);
            if (frame.opcode == .close) return error.Closed;
        }
    }
};

const Frame = struct {
    opcode: Opcode,
    payload: []u8,
};

const Opcode = enum(u8) {
    continuation = 0x0,
    text = 0x1,
    binary = 0x2,
    close = 0x8,
    ping = 0x9,
    pong = 0xA,
    other = 0xFF,
};

pub fn parseWsUrl(url: []const u8) !WsTarget {
    if (!std.mem.startsWith(u8, url, "ws://")) return error.UnsupportedScheme;
    const rest = url["ws://".len..];
    const slash_index = std.mem.indexOfScalar(u8, rest, '/') orelse return error.InvalidUrl;
    const host_port = rest[0..slash_index];
    const path = rest[slash_index..];

    const colon_index = std.mem.lastIndexOfScalar(u8, host_port, ':') orelse return error.InvalidUrl;
    const host = host_port[0..colon_index];
    const port = try std.fmt.parseInt(u16, host_port[colon_index + 1 ..], 10);

    return .{
        .host = host,
        .port = port,
        .path = path,
    };
}

pub fn encodeMaskedTextFrame(buffer: []u8, text: []const u8) ![]const u8 {
    if (text.len > 65535) return error.MessageTooLarge;

    const header_len: usize = if (text.len <= 125) 6 else 8;
    if (buffer.len < text.len + header_len) return error.BufferTooSmall;

    buffer[0] = 0x81;
    if (text.len <= 125) {
        buffer[1] = 0x80 | @as(u8, @intCast(text.len));
    } else {
        buffer[1] = 0x80 | 126;
        buffer[2] = @as(u8, @intCast((text.len >> 8) & 0xff));
        buffer[3] = @as(u8, @intCast(text.len & 0xff));
    }

    var mask: [4]u8 = undefined;
    std.crypto.random.bytes(&mask);
    const mask_start: usize = if (text.len <= 125) 2 else 4;
    @memcpy(buffer[mask_start .. mask_start + 4], &mask);

    for (text, 0..) |byte, index| {
        buffer[mask_start + 4 + index] = byte ^ mask[index % 4];
    }

    return buffer[0 .. text.len + header_len];
}

pub fn decodeServerTextFrame(allocator: std.mem.Allocator, frame: []const u8) ![]u8 {
    const parsed = try readFrameBytes(frame, allocator);
    if (parsed.opcode != .text) {
        allocator.free(parsed.payload);
        return error.NotTextFrame;
    }
    return parsed.payload;
}

fn readFrame(stream: std.net.Stream, allocator: std.mem.Allocator) !Frame {
    var header: [2]u8 = undefined;
    try readExact(stream, &header);
    return readFrameFromHeader(stream, allocator, header);
}

fn readFrameBytes(frame: []const u8, allocator: std.mem.Allocator) !Frame {
    if (frame.len < 2) return error.InvalidFrame;
    const header = frame[0..2];
    var remainder = frame[2..];
    return readFrameFromHeaderBytes(allocator, header, &remainder);
}

fn readFrameFromHeader(stream: std.net.Stream, allocator: std.mem.Allocator, header: [2]u8) !Frame {
    return readFrameFromHeaderBytesStream(stream, allocator, header);
}

fn readFrameFromHeaderBytesStream(stream: std.net.Stream, allocator: std.mem.Allocator, header: [2]u8) !Frame {
    var length: usize = header[1] & 0x7f;
    var extended: [8]u8 = undefined;
    if (length == 126) {
        try readExact(stream, extended[0..2]);
        length = (@as(usize, extended[0]) << 8) | @as(usize, extended[1]);
    } else if (length == 127) {
        try readExact(stream, extended[0..8]);
        length = 0;
        for (extended[0..8]) |byte| {
            length = (length << 8) | @as(usize, byte);
        }
    }

    const masked = (header[1] & 0x80) != 0;
    var mask: [4]u8 = undefined;
    if (masked) try readExact(stream, &mask);

    const payload = try allocator.alloc(u8, length);
    errdefer allocator.free(payload);
    if (length > 0) {
        try readExact(stream, payload);
    }
    if (masked) {
        for (payload, 0..) |*byte, index| {
            byte.* ^= mask[index % 4];
        }
    }

    return .{
        .opcode = opcodeFromByte(header[0] & 0x0f),
        .payload = payload,
    };
}

fn readFrameFromHeaderBytes(allocator: std.mem.Allocator, header: []const u8, remainder: *[]const u8) !Frame {
    var length: usize = header[1] & 0x7f;
    if (length == 126) {
        if (remainder.*.len < 2) return error.InvalidFrame;
        length = (@as(usize, remainder.*[0]) << 8) | @as(usize, remainder.*[1]);
        remainder.* = remainder.*[2..];
    } else if (length == 127) {
        if (remainder.*.len < 8) return error.InvalidFrame;
        length = 0;
        for (remainder.*[0..8]) |byte| {
            length = (length << 8) | @as(usize, byte);
        }
        remainder.* = remainder.*[8..];
    }

    const masked = (header[1] & 0x80) != 0;
    var mask: [4]u8 = undefined;
    if (masked) {
        if (remainder.*.len < 4) return error.InvalidFrame;
        @memcpy(&mask, remainder.*[0..4]);
        remainder.* = remainder.*[4..];
    }

    if (remainder.*.len < length) return error.InvalidFrame;
    const payload = try allocator.alloc(u8, length);
    errdefer allocator.free(payload);
    if (length > 0) {
        @memcpy(payload, remainder.*[0..length]);
        remainder.* = remainder.*[length..];
    }
    if (masked) {
        for (payload, 0..) |*byte, index| {
            byte.* ^= mask[index % 4];
        }
    }

    return .{
        .opcode = opcodeFromByte(header[0] & 0x0f),
        .payload = payload,
    };
}

fn opcodeFromByte(value: u8) Opcode {
    return switch (value) {
        0x0 => .continuation,
        0x1 => .text,
        0x2 => .binary,
        0x8 => .close,
        0x9 => .ping,
        0xA => .pong,
        else => .other,
    };
}

fn readExact(stream: std.net.Stream, buffer: []u8) !void {
    var index: usize = 0;
    while (index < buffer.len) {
        const n = try stream.read(buffer[index..]);
        if (n == 0) return error.EndOfStream;
        index += n;
    }
}
