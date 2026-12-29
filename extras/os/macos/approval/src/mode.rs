// Approval mode of the protected system installation.
// Decisions are pure functions; the file and the prompt are passed in.
use std::{fs, io::{self, Write}, os::unix::fs::{MetadataExt, OpenOptionsExt}, path::PathBuf};

pub const MODE_FILE: &str = "/Library/PrivilegedHelperTools/com.bezrabotnyi.gptadmin-approval.mode";

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum Mode { #[default] Manual, Automatic }

/// Where a run request came from. Only the system Client sets VerifiedOwner,
/// after the Server verified a direct full owner connection.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Origin { VerifiedOwner, Unverified }

impl Mode {
    pub fn name(self) -> &'static str { match self { Mode::Manual => "manual", Mode::Automatic => "automatic" } }
    pub fn from_name(value: &str) -> Result<Mode, String> {
        match value { "manual" => Ok(Mode::Manual), "automatic" => Ok(Mode::Automatic), _ => Err("expected manual or automatic".into()) }
    }
    /// The text the person reads in the local prompt before the change.
    pub fn prompt(self) -> &'static str {
        match self {
            Mode::Manual => "Включить ручное подтверждение каждой команды владельца через Touch ID или пароль администратора на этом Mac.",
            Mode::Automatic => "Разрешить на этом Mac выполнение команд владельца из системного клиента BezHands с правами root без дальнейших запросов. Действует до следующей смены режима.",
        }
    }
}

/// No stored file means manual.
pub fn parse(stored: Option<&str>) -> Result<Mode, String> { stored.map_or(Ok(Mode::Manual), Mode::from_name) }

/// Automatic skips the prompt only for a verified owner request; everything else asks.
pub fn authorize_run(mode: Mode, origin: Origin, confirm: impl FnOnce() -> Result<(), String>) -> Result<(), String> {
    match (mode, origin) { (Mode::Automatic, Origin::VerifiedOwner) => Ok(()), _ => confirm() }
}

/// Every change, in either direction, needs the system caller and a fresh local authentication.
pub fn change(next: Mode, system_caller: bool, authenticate: impl FnOnce(&str) -> Result<(), String>, save: impl FnOnce(Mode) -> Result<(), String>) -> Result<Mode, String> {
    if !system_caller { return Err("use the system Client or an administrator CLI as root".into()); }
    authenticate(next.prompt())?;
    save(next)?;
    Ok(next)
}

// Adapters: the root-owned mode file.

pub fn read_stored() -> Result<Mode, String> {
    match fs::symlink_metadata(MODE_FILE) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => return parse(None),
        Ok(m) if m.is_file() && m.uid() == 0 && m.mode() & 0o022 == 0 && m.len() <= 16 => (),
        _ => return Err("untrusted mode file".into()),
    }
    parse(Some(&fs::read_to_string(MODE_FILE).map_err(|e| e.to_string())?))
}

pub fn persist(mode: Mode) -> Result<(), String> {
    let tmp = PathBuf::from(format!("{MODE_FILE}.{}", std::process::id()));
    let write = || -> io::Result<()> {
        let mut f = fs::OpenOptions::new().write(true).create_new(true).mode(0o644).open(&tmp)?;
        f.write_all(mode.name().as_bytes())?;
        f.sync_all()?;
        fs::rename(&tmp, MODE_FILE)
    };
    write().map_err(|e| { let _ = fs::remove_file(&tmp); e.to_string() })
}
