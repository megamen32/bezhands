use super::mode::*;
use std::cell::Cell;

#[test]
fn manual_is_the_default() {
    assert_eq!(parse(None), Ok(Mode::Manual));
    assert_eq!(Mode::default(), Mode::Manual);
}

#[test]
fn stored_mode_is_read_exactly() {
    assert_eq!(parse(Some("automatic")), Ok(Mode::Automatic));
    assert_eq!(parse(Some("manual")), Ok(Mode::Manual));
    assert!(parse(Some("automatic\n")).is_err());
    assert!(parse(Some("auto")).is_err());
}

#[test]
fn automatic_still_asks_for_an_unverified_request_and_refuses_on_decline() {
    let asked = Cell::new(false);
    let result = authorize_run(Mode::Automatic, Origin::Unverified, || { asked.set(true); Err("declined".into()) });
    assert!(asked.get(), "an unverified request must get the local prompt");
    assert_eq!(result, Err("declined".into()));
}

#[test]
fn automatic_skips_the_prompt_only_for_a_verified_owner_request() {
    assert_eq!(authorize_run(Mode::Automatic, Origin::VerifiedOwner, || panic!("no prompt in automatic for the owner")), Ok(()));
    let asked = Cell::new(false);
    assert_eq!(authorize_run(Mode::Manual, Origin::VerifiedOwner, || { asked.set(true); Ok(()) }), Ok(()));
    assert!(asked.get(), "manual asks even the owner");
}

#[test]
fn mode_change_without_fresh_local_authentication_is_refused() {
    let saved = Cell::new(None);
    let result = change(Mode::Automatic, true, |_| Err("cancelled".into()), |m| { saved.set(Some(m)); Ok(()) });
    assert!(result.is_err());
    assert_eq!(saved.get(), None, "nothing may be written without fresh authentication");
}

#[test]
fn mode_change_asks_in_both_directions_and_then_saves() {
    for next in [Mode::Automatic, Mode::Manual] {
        let asked = Cell::new(false);
        let saved = Cell::new(None);
        let result = change(next, true, |text| { assert!(!text.is_empty()); asked.set(true); Ok(()) }, |m| { saved.set(Some(m)); Ok(()) });
        assert_eq!(result, Ok(next));
        assert!(asked.get());
        assert_eq!(saved.get(), Some(next));
    }
}

#[test]
fn mode_change_needs_the_system_caller() {
    let result = change(Mode::Automatic, false, |_| panic!("no prompt for a refused caller"), |_| panic!("no write"));
    assert!(result.is_err());
}
