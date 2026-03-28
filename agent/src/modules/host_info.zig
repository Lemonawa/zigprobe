const std = @import("std");
const builtin = @import("builtin");

pub const Sample = struct {
    hostname: []u8,
    platform: []const u8,
    arch: []const u8,
    kernel: []const u8,
    agent_version: []const u8,

    pub fn deinit(self: *Sample, allocator: std.mem.Allocator) void {
        allocator.free(self.hostname);
        self.* = undefined;
    }
};

pub fn collect(allocator: std.mem.Allocator, agent_version: []const u8) !Sample {
    var hostname_buf: [std.posix.HOST_NAME_MAX]u8 = undefined;
    const hostname_slice: []const u8 = std.posix.gethostname(&hostname_buf) catch "unknown";

    return .{
        .hostname = try allocator.dupe(u8, hostname_slice),
        .platform = @tagName(builtin.os.tag),
        .arch = @tagName(builtin.cpu.arch),
        .kernel = @tagName(builtin.os.tag),
        .agent_version = agent_version,
    };
}
