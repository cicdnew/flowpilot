use std::process::Command;

fn pkg_config_flags(pkg: &str, mode: &str) -> Vec<String> {
    let output = Command::new("pkg-config")
        .arg(mode)
        .arg(pkg)
        .output()
        .unwrap_or_else(|e| panic!("failed to run pkg-config for {pkg}: {e}"));
    if !output.status.success() {
        panic!(
            "pkg-config {mode} {pkg} failed: {}",
            String::from_utf8_lossy(&output.stderr)
        );
    }
    String::from_utf8_lossy(&output.stdout)
        .split_whitespace()
        .map(str::to_string)
        .collect()
}

fn main() {
    println!("cargo:rerun-if-changed=c_shim/gtk_ui.c");
    println!("cargo:rerun-if-changed=c_shim/gtk_ui.h");
    println!("cargo:rerun-if-changed=c_shim/sqlite_crypto_shim.c");
    println!("cargo:rerun-if-changed=c_shim/sqlite_crypto_shim.h");

    let mut build = cc::Build::new();
    build.file("c_shim/sqlite_crypto_shim.c");
    build.file("c_shim/gtk_ui.c");
    build.flag_if_supported("-O3");
    build.flag_if_supported("-Wall");
    build.flag_if_supported("-Wextra");
    build.flag_if_supported("-Wno-unused-parameter");

    let mut link_libs = Vec::new();
    let mut link_dirs = Vec::new();

    for pkg in ["gtk+-3.0", "sqlite3", "libcrypto"] {
        for flag in pkg_config_flags(pkg, "--cflags") {
            if let Some(inc) = flag.strip_prefix("-I") {
                build.include(inc);
            } else {
                build.flag(&flag);
            }
        }
        for flag in pkg_config_flags(pkg, "--libs") {
            if let Some(lib) = flag.strip_prefix("-l") {
                link_libs.push(lib.to_string());
            } else if let Some(dir) = flag.strip_prefix("-L") {
                link_dirs.push(dir.to_string());
            }
        }
    }

    // Compile C static archive BEFORE emitting system -l flags so GNU ld
    // sees the archive before dynamic deps under --as-needed.
    build.compile("flowpilot_rust_native_shims");

    for dir in link_dirs {
        println!("cargo:rustc-link-search=native={dir}");
    }
    for lib in link_libs {
        println!("cargo:rustc-link-lib={lib}");
    }
}
