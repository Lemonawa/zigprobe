const std = @import("std");

pub const TaskPolicy = enum {
    disabled,
    whitelist,
    allowlist,
};

pub const TaskExecution = struct {
    command: []u8,
    success: bool,
    exit_code: i32,
    stdout: []u8,
    stderr: []u8,

    pub fn deinit(self: *TaskExecution, allocator: std.mem.Allocator) void {
        allocator.free(self.command);
        allocator.free(self.stdout);
        allocator.free(self.stderr);
        self.* = undefined;
    }
};

pub const Executor = struct {
    policy: TaskPolicy = .disabled,

    pub fn init(policy: TaskPolicy) Executor {
        return .{ .policy = policy };
    }

    pub fn execute(self: Executor, allocator: std.mem.Allocator, command: []const u8) !TaskExecution {
        if (self.policy == .disabled) return error.Disabled;
        return .{
            .command = try allocator.dupe(u8, command),
            .success = false,
            .exit_code = 0,
            .stdout = try allocator.dupe(u8, ""),
            .stderr = try allocator.dupe(u8, "task execution is not implemented yet"),
        };
    }
};
