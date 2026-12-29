use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use infoflow_agent::files::{
    self, delete_path, list_dir, mkdir, read_file, rename_path, validate_path, write_file,
    DEFAULT_MAX_FILE_BYTES,
};
use serde_json::json;
use std::fs;
use std::path::{Path, PathBuf};

struct TempDirGuard(PathBuf);

impl TempDirGuard {
    fn new(prefix: &str) -> Self {
        let dir = std::env::temp_dir().join(format!("{}-{}", prefix, uuid::Uuid::new_v4()));
        fs::create_dir_all(&dir).expect("create isolated temp dir");
        Self(dir)
    }

    fn path(&self) -> &Path {
        &self.0
    }
}

impl Drop for TempDirGuard {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

fn assert_no_temp_files_in(dir: &Path) {
    if !dir.exists() {
        return;
    }
    for entry in fs::read_dir(dir).expect("read dir").flatten() {
        let name = entry.file_name().to_string_lossy().into_owned();
        assert!(
            !name.contains(".if_tmp."),
            "stale atomic temp file leaked in {}: {}",
            dir.display(),
            name
        );
    }
}

#[test]
fn files_crud_end_to_end_write_list_read_mkdir_rename_delete() {
    let tmp = TempDirGuard::new("infoflow-files-crud");
    let root = tmp.path();

    // 1. mkdir nested directories
    let sub_dir = root.join("alpha").join("nested");
    let mk_res = mkdir(Some(json!({ "path": sub_dir.to_string_lossy() }))).expect("mkdir");
    assert!(sub_dir.is_dir());
    assert_eq!(mk_res["path"], sub_dir.to_string_lossy().as_ref());

    // 2. write text file and binary file (containing NUL bytes)
    let text_file = root.join("hello.txt");
    let bin_file = root.join("payload.bin");
    let text_bytes = b"InfoFlow integration test content\nline 2\n";
    let bin_bytes: &[u8] = &[0x00, 0x01, 0x02, 0xFE, 0xFF, 0x00, 0x42];

    let w_text = write_file(Some(json!({
        "path": text_file.to_string_lossy(),
        "content_b64": B64.encode(text_bytes),
    })))
    .expect("write text file");
    assert_eq!(w_text["size"], text_bytes.len());

    let w_bin = write_file(Some(json!({
        "path": bin_file.to_string_lossy(),
        "content_b64": B64.encode(bin_bytes),
    })))
    .expect("write bin file");
    assert_eq!(w_bin["size"], bin_bytes.len());

    assert_no_temp_files_in(root);

    // 3. list_dir: directories sorted first, then files alphabetically
    let listed = list_dir(Some(json!({ "path": root.to_string_lossy() }))).expect("list_dir");
    let entries = listed["entries"].as_array().expect("entries array");
    let names: Vec<&str> = entries
        .iter()
        .map(|e| e["name"].as_str().unwrap())
        .collect();
    assert_eq!(names, vec!["alpha", "hello.txt", "payload.bin"]);
    assert_eq!(entries[0]["is_dir"], true);
    assert_eq!(entries[1]["is_dir"], false);
    assert_eq!(entries[1]["size"], text_bytes.len() as u64);
    assert_eq!(entries[2]["is_dir"], false);
    assert_eq!(entries[2]["size"], bin_bytes.len() as u64);

    // 4. read text file & binary file
    let r_text = read_file(Some(json!({ "path": text_file.to_string_lossy() }))).expect("read text");
    assert_eq!(r_text["name"], "hello.txt");
    assert_eq!(r_text["size"], text_bytes.len());
    assert_eq!(r_text["is_text"], true);
    assert_eq!(
        r_text["content_text"],
        std::str::from_utf8(text_bytes).unwrap()
    );
    assert_eq!(
        B64.decode(r_text["content_b64"].as_str().unwrap()).unwrap(),
        text_bytes
    );

    let r_bin = read_file(Some(json!({ "path": bin_file.to_string_lossy() }))).expect("read bin");
    assert_eq!(r_bin["is_text"], false);
    assert!(r_bin["content_text"].is_null());
    assert_eq!(
        B64.decode(r_bin["content_b64"].as_str().unwrap()).unwrap(),
        bin_bytes
    );

    // 5. rename file into nested directory
    let renamed = sub_dir.join("renamed.txt");
    let rn = rename_path(Some(json!({
        "from": text_file.to_string_lossy(),
        "to": renamed.to_string_lossy(),
    })))
    .expect("rename_path");
    assert_eq!(rn["to"], renamed.to_string_lossy().as_ref());
    assert!(!text_file.exists());
    assert!(renamed.is_file());

    let r_renamed =
        read_file(Some(json!({ "path": renamed.to_string_lossy() }))).expect("read renamed");
    assert_eq!(
        r_renamed["content_text"],
        std::str::from_utf8(text_bytes).unwrap()
    );

    // 6. delete file and recursive directory
    delete_path(Some(json!({ "path": bin_file.to_string_lossy() }))).expect("delete file");
    assert!(!bin_file.exists());

    let alpha_dir = root.join("alpha");
    delete_path(Some(json!({ "path": alpha_dir.to_string_lossy() }))).expect("delete dir");
    assert!(!alpha_dir.exists());

    let after = list_dir(Some(json!({ "path": root.to_string_lossy() }))).expect("list empty");
    assert!(after["entries"].as_array().unwrap().is_empty());
}

#[test]
fn files_path_traversal_relative_and_null_byte_blocked() {
    let tmp = TempDirGuard::new("infoflow-files-traversal");
    let base = tmp.path().to_string_lossy().into_owned();
    let valid_file = tmp.path().join("legit.txt").to_string_lossy().into_owned();
    write_file(Some(json!({
        "path": valid_file,
        "content_b64": B64.encode(b"safe")
    })))
    .expect("seed legit file");

    let bad_paths = [
        format!("{}/../escape.txt", base),
        format!("{}/sub/../../escape.txt", base),
        "/tmp/../etc/passwd".to_string(),
        "/..".to_string(),
        "relative/file.txt".to_string(),
        "./relative.txt".to_string(),
        "../parent.txt".to_string(),
        format!("{}/null\0byte.txt", base),
    ];

    for bad in &bad_paths {
        assert!(
            validate_path(bad).is_err(),
            "validate_path must reject '{}'",
            bad
        );
        assert!(
            list_dir(Some(json!({ "path": bad }))).is_err(),
            "list_dir must reject '{}'",
            bad
        );
        assert!(
            read_file(Some(json!({ "path": bad }))).is_err(),
            "read_file must reject '{}'",
            bad
        );
        assert!(
            write_file(Some(json!({
                "path": bad,
                "content_b64": B64.encode(b"evil")
            })))
            .is_err(),
            "write_file must reject '{}'",
            bad
        );
        assert!(
            mkdir(Some(json!({ "path": bad }))).is_err(),
            "mkdir must reject '{}'",
            bad
        );
        assert!(
            rename_path(Some(json!({ "from": bad, "to": valid_file }))).is_err(),
            "rename_path(from) must reject '{}'",
            bad
        );
        assert!(
            rename_path(Some(json!({ "from": valid_file, "to": bad }))).is_err(),
            "rename_path(to) must reject '{}'",
            bad
        );
        assert!(
            delete_path(Some(json!({ "path": bad }))).is_err(),
            "delete_path must reject '{}'",
            bad
        );
    }

    // Legit file untouched and no temp files leaked
    let still_ok = read_file(Some(json!({ "path": valid_file }))).expect("legit file intact");
    assert_eq!(still_ok["content_text"], "safe");
    assert_no_temp_files_in(tmp.path());
}

#[test]
fn files_root_protection_across_all_mutating_operations() {
    let tmp = TempDirGuard::new("infoflow-files-root-guard");
    let safe_path = tmp.path().join("dummy.txt").to_string_lossy().into_owned();

    #[cfg(windows)]
    let root_variants: &[&str] = &["/", "/.", "///", "/./.", "C:\\", "C:/", "C:\\."];
    #[cfg(not(windows))]
    let root_variants: &[&str] = &["/", "/.", "///", "/./."];

    for &raw in root_variants {
        let del_err = delete_path(Some(json!({ "path": raw }))).unwrap_err();
        assert!(
            del_err.contains("refusing to delete root"),
            "delete_path({}) unexpected err: {}",
            raw,
            del_err
        );

        let wr_err = write_file(Some(json!({
            "path": raw,
            "content_b64": B64.encode(b"x")
        })))
        .unwrap_err();
        assert!(
            wr_err.contains("cannot overwrite root"),
            "write_file({}) unexpected err: {}",
            raw,
            wr_err
        );

        let mk_err = mkdir(Some(json!({ "path": raw }))).unwrap_err();
        assert!(
            mk_err.contains("invalid directory path"),
            "mkdir({}) unexpected err: {}",
            raw,
            mk_err
        );

        let rn_from = rename_path(Some(json!({ "from": raw, "to": safe_path }))).unwrap_err();
        assert!(
            rn_from.contains("cannot rename root"),
            "rename_path(from={}) unexpected err: {}",
            raw,
            rn_from
        );

        let rn_to = rename_path(Some(json!({ "from": safe_path, "to": raw }))).unwrap_err();
        assert!(
            rn_to.contains("cannot rename root"),
            "rename_path(to={}) unexpected err: {}",
            raw,
            rn_to
        );
    }

    #[cfg(unix)]
    {
        let root_link = tmp.path().join("symlink_to_root");
        std::os::unix::fs::symlink("/", &root_link).expect("create symlink to /");
        for suffix in ["", "/", "/."] {
            let p = format!("{}{}", root_link.display(), suffix);
            let err = delete_path(Some(json!({ "path": p }))).unwrap_err();
            assert!(
                err.contains("refusing to delete root"),
                "symlink root delete({}) unexpected err: {}",
                p,
                err
            );
            let w_err = write_file(Some(json!({
                "path": p,
                "content_b64": B64.encode(b"nope")
            })))
            .unwrap_err();
            assert!(w_err.contains("cannot overwrite root"));
        }
        // Special non-regular file read must be blocked
        let dev_err = read_file(Some(json!({ "path": "/dev/zero" }))).unwrap_err();
        assert!(dev_err.contains("special or non-regular"));
        let _ = fs::remove_file(&root_link);
    }
}

#[test]
fn files_size_limit_enforcement_on_read_and_write() {
    let tmp = TempDirGuard::new("infoflow-files-limits");
    let oversized_path = tmp.path().join("too_big.bin");

    // 1. write_file rejects payloads > DEFAULT_MAX_FILE_BYTES (10 MiB)
    let over_limit = vec![b'A'; DEFAULT_MAX_FILE_BYTES + 1];
    let w_err = write_file(Some(json!({
        "path": oversized_path.to_string_lossy(),
        "content_b64": B64.encode(&over_limit),
    })))
    .unwrap_err();
    assert!(
        w_err.contains("10 MiB"),
        "expected 10 MiB limit error, got: {}",
        w_err
    );
    assert!(
        !oversized_path.exists(),
        "oversized file must not be created"
    );
    assert_no_temp_files_in(tmp.path());

    // 2. write_file rejects invalid base64 without leaking temp files
    let bad_b64_path = tmp.path().join("bad_b64.txt");
    let b64_err = write_file(Some(json!({
        "path": bad_b64_path.to_string_lossy(),
        "content_b64": "!!!not-valid-base64!!!",
    })))
    .unwrap_err();
    assert!(b64_err.contains("invalid base64"));
    assert!(!bad_b64_path.exists());
    assert_no_temp_files_in(tmp.path());

    // 3. read_file enforces exact max_bytes boundary
    let sample_path = tmp.path().join("sized.txt");
    let sample_data = b"0123456789abcdef"; // 16 bytes
    write_file(Some(json!({
        "path": sample_path.to_string_lossy(),
        "content_b64": B64.encode(sample_data),
    })))
    .expect("write sample");

    let exact_ok = read_file(Some(json!({
        "path": sample_path.to_string_lossy(),
        "max_bytes": 16
    })))
    .expect("exact max_bytes boundary should succeed");
    assert_eq!(exact_ok["size"], 16);

    let one_under = read_file(Some(json!({
        "path": sample_path.to_string_lossy(),
        "max_bytes": 15
    })))
    .unwrap_err();
    assert!(
        one_under.contains("exceeds max readable size"),
        "unexpected error: {}",
        one_under
    );

    // 4. read_file refuses to read a directory
    let dir_err = read_file(Some(json!({
        "path": tmp.path().to_string_lossy()
    })))
    .unwrap_err();
    assert!(dir_err.contains("directory"));
}

#[test]
fn files_atomic_write_overwrite_and_cleanup_on_failure() {
    let tmp = TempDirGuard::new("infoflow-files-atomic");

    // 1. Auto-creates missing parent directories and writes atomically
    let nested_file = tmp.path().join("auto_parent").join("deep").join("config.txt");
    write_file(Some(json!({
        "path": nested_file.to_string_lossy(),
        "content_b64": B64.encode(b"version-1"),
        "mode_octal": "0600"
    })))
    .expect("initial atomic write");
    assert_eq!(fs::read_to_string(&nested_file).unwrap(), "version-1");
    assert_no_temp_files_in(nested_file.parent().unwrap());

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let mode = fs::metadata(&nested_file).unwrap().permissions().mode() & 0o777;
        assert_eq!(mode, 0o600);
    }

    // 2. Atomic overwrite preserves content integrity and leaves zero temp files
    write_file(Some(json!({
        "path": nested_file.to_string_lossy(),
        "content_b64": B64.encode(b"version-2-replaced-atomically"),
    })))
    .expect("overwrite atomic write");
    assert_eq!(
        fs::read_to_string(&nested_file).unwrap(),
        "version-2-replaced-atomically"
    );
    assert_no_temp_files_in(nested_file.parent().unwrap());

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let mode = fs::metadata(&nested_file).unwrap().permissions().mode() & 0o777;
        assert_eq!(mode, 0o600, "overwrite without mode_octal should preserve mode");
    }

    // 3. When atomic rename fails (target path is an existing directory), temp file is cleaned up
    let existing_dir = tmp.path().join("occupied_dir");
    fs::create_dir_all(&existing_dir).expect("create occupied dir");
    let fail_res = files::write_file(Some(json!({
        "path": existing_dir.to_string_lossy(),
        "content_b64": B64.encode(b"cannot overwrite dir"),
    })));
    assert!(
        fail_res.is_err(),
        "writing over an existing directory must fail"
    );
    assert!(existing_dir.is_dir(), "existing directory must remain intact");
    assert_no_temp_files_in(tmp.path());
}
