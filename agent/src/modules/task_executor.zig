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
        if (!isAllowed(command)) return error.Forbidden;

        const result = try std.process.Child.run(.{
            .allocator = allocator,
            .argv = &.{ "sh", "-c", command },
            .max_output_bytes = 32 * 1024,
        });
        const exit_code: i32 = switch (result.term) {
            .Exited => |code| code,
            else => 1,
        };

        return .{
            .command = try allocator.dupe(u8, command),
            .success = exit_code == 0,
            .exit_code = exit_code,
            .stdout = result.stdout,
            .stderr = result.stderr,
        };
    }
};

pub fn isAllowed(command: []const u8) bool {
    const prefixes = [_][]const u8{
        "uptime",
        "df",
        "whoami",
        "uname",
        "echo",
        "export",
        "printf",
    };

    for (prefixes) |prefix| {
        if (std.mem.startsWith(u8, command, prefix)) return true;
    }
    return false;
}
