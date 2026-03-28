pub const Sample = struct {
    probes_run: u32 = 0,
    probes_succeeded: u32 = 0,
    probes_failed: u32 = 0,
};

pub fn collect() Sample {
    return .{};
}
