use std::ffi::c_void;

type Completion = Box<dyn FnOnce(bool) + Send>;

unsafe extern "C" {
    fn harnessly_authorize_microphone(
        context: *mut c_void,
        complete: extern "C" fn(*mut c_void, bool),
    );
}

pub fn authorize(complete: Completion) {
    #[cfg(feature = "smoke")]
    if fake_recording().is_some() {
        complete(true);
        return;
    }
    let context = Box::into_raw(Box::new(complete)).cast();
    // Swift takes this context until its one completion on the CEF UI thread.
    unsafe { harnessly_authorize_microphone(context, finish) }
}

extern "C" fn finish(context: *mut c_void, allowed: bool) {
    let complete = unsafe { Box::from_raw(context.cast::<Completion>()) };
    complete(allowed);
}

#[cfg(feature = "smoke")]
pub fn fake_recording() -> Option<String> {
    std::env::var_os("HARNESSLY_CEF_SMOKE")
        .or_else(|| std::env::var_os("HARNESSLY_CEF_ONBOARDING_SMOKE"))?;
    std::env::var("HARNESSLY_CEF_FAKE_MICROPHONE").ok()
}
