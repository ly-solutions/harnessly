use std::sync::OnceLock;

unsafe extern "C" {
  fn mach_continuous_time() -> u64;
}

struct Clock {
  scale: libc::mach_timebase_info,
  launch_ns: u64,
}

impl Clock {
  fn now_ns(scale: &libc::mach_timebase_info) -> u64 {
    let ticks = unsafe { mach_continuous_time() };
    (u128::from(ticks) * u128::from(scale.numer) / u128::from(scale.denom)) as u64
  }

  fn new() -> Option<Self> {
    std::env::var_os("HARNESSLY_CEF_STARTUP_PROOF")?;
    let mut scale = libc::mach_timebase_info { numer: 0, denom: 0 };
    if unsafe { libc::mach_timebase_info(&mut scale) } != 0 || scale.denom == 0 {
      return None;
    }
    // Node's process.hrtime uses the same Mach clock on macOS.
    let launch_ns = std::env::var("HARNESSLY_CEF_BENCH_EXEC_NS")
      .ok()
      .and_then(|value| value.parse::<u64>().ok())
      .unwrap_or_else(|| Self::now_ns(&scale));
    Some(Self { scale, launch_ns })
  }
}

pub fn mark(phase: &str) {
  static CLOCK: OnceLock<Option<Clock>> = OnceLock::new();
  let Some(clock) = CLOCK.get_or_init(Clock::new) else {
    return;
  };
  let Some(ns) = Clock::now_ns(&clock.scale).checked_sub(clock.launch_ns) else {
    return;
  };
  eprintln!("desktop-startup {phase} {:.2}", ns as f64 / 1_000_000.0);
}
