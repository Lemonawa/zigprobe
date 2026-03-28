const std = @import("std");

pub const TerminalBridge = struct {
    enabled: bool = false,

    pub fn init(enabled: bool) TerminalBridge {
        return .{ .enabled = enabled };
    }

    pub fn open(self: TerminalBridge, allocator: std.mem.Allocator, session_id: []const u8) !Session {
        if (!self.enabled) return error.Disabled;
        return .{
            .id = try allocator.dupe(u8, session_id),
            .rows = 24,
            .cols = 80,
        };
    }
};

pub const Session = struct {
    id: []u8,
    rows: u16,
    cols: u16,

    pub fn deinit(self: *Session, allocator: std.mem.Allocator) void {
        allocator.free(self.id);
        self.* = undefined;
    }
};
