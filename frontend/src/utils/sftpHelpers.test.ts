import test from "node:test";
import assert from "node:assert/strict";
import type { SSHHost } from "../api/types.ts";
import {
  type SftpViewsByHost,
  applyHostListError,
  applyHostListSuccess,
  applyHostUnsupported,
  clampMenuPosition,
  getSftpUnsupportedReason,
  hostSupportsSftp,
  isLatestHostRequestSeq,
  joinPosixPath,
  nextHostRequestSeq,
  parentPosixPath,
  posixSingleQuote,
  releaseSurfaceFromConflict,
  resolveConflictTargetSurface,
  setHostViewLoading,
  shouldRefreshDirOnEditSync,
  shouldRefreshDirOnUploadFinish,
  validateRemoteEntryName,
} from "./sftpHelpers.ts";

function makeHost(overrides: Partial<SSHHost>): SSHHost {
  return {
    id: "h1",
    folder_id: null,
    name: "test-host",
    protocol: "ssh",
    address: "10.0.0.1",
    port: 22,
    username: "alice",
    credential_id: "cred-1",
    keepalive_sec: 15,
    timeout_sec: 10,
    tags: [],
    notes: "",
    sort_order: 0,
    jump_host_ids: [],
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

test("validateRemoteEntryName rejects invalid names and accepts valid ones", () => {
  assert.ok(validateRemoteEntryName("") !== null);
  assert.ok(validateRemoteEntryName("   ") !== null);
  assert.ok(validateRemoteEntryName(".") !== null);
  assert.ok(validateRemoteEntryName("..") !== null);
  assert.ok(validateRemoteEntryName("a/b") !== null);
  assert.ok(validateRemoteEntryName("/abs") !== null);
  assert.ok(validateRemoteEntryName("a\\b") !== null);
  assert.ok(validateRemoteEntryName("bad\0name") !== null);

  assert.equal(validateRemoteEntryName("config.yaml"), null);
  assert.equal(validateRemoteEntryName(".env.local"), null);
  assert.equal(validateRemoteEntryName("my file (1).txt"), null);
  assert.equal(validateRemoteEntryName("測試檔案.conf"), null);
});

test("posixSingleQuote escapes single quotes safely", () => {
  assert.equal(posixSingleQuote("/var/log"), "'/var/log'");
  assert.equal(posixSingleQuote("/tmp/it's here"), "'/tmp/it'\\''s here'");
  assert.equal(posixSingleQuote("a b'c'd"), "'a b'\\''c'\\''d'");
});

test("joinPosixPath and parentPosixPath handle root and nested paths", () => {
  assert.equal(joinPosixPath("/", "etc"), "/etc");
  assert.equal(joinPosixPath("/var/log/", "syslog"), "/var/log/syslog");
  assert.equal(joinPosixPath("/var/log", "/etc/hosts"), "/etc/hosts");

  assert.equal(parentPosixPath("/"), "/");
  assert.equal(parentPosixPath("/etc"), "/");
  assert.equal(parentPosixPath("/var/log/"), "/var");
});

test("clampMenuPosition keeps menu inside viewport bounds", () => {
  assert.deepEqual(clampMenuPosition(100, 120, 1280, 720), {
    left: 100,
    top: 120,
  });
  assert.deepEqual(clampMenuPosition(1250, 700, 1280, 720, 216, 300), {
    left: 1064,
    top: 420,
  });
  assert.deepEqual(clampMenuPosition(-20, -10, 1280, 720), {
    left: 8,
    top: 8,
  });
});

test("hostSupportsSftp and getSftpUnsupportedReason handle SSH, VNC, Windows RDP, and xRDP", () => {
  const sshOk = makeHost({ protocol: "ssh" });
  assert.equal(hostSupportsSftp(sshOk), true);
  assert.equal(getSftpUnsupportedReason(sshOk), null);

  const sshDisabled = makeHost({ protocol: "ssh", disable_sftp: true });
  assert.equal(hostSupportsSftp(sshDisabled), false);
  assert.match(getSftpUnsupportedReason(sshDisabled) ?? "", /停用 SFTP/);

  const vncOk = makeHost({ protocol: "vnc", port: 5901 });
  assert.equal(hostSupportsSftp(vncOk), true);
  assert.equal(getSftpUnsupportedReason(vncOk), null);

  const vncNoCred = makeHost({ protocol: "vnc", port: 5901, credential_id: "" });
  assert.equal(hostSupportsSftp(vncNoCred), false);
  assert.match(getSftpUnsupportedReason(vncNoCred) ?? "", /VNC/);

  const winRdp = makeHost({
    protocol: "rdp",
    port: 3389,
    rdp_options: { server_type: "windows", ssh_credential_id: "cred-ssh" },
  });
  assert.equal(hostSupportsSftp(winRdp), false);
  assert.match(getSftpUnsupportedReason(winRdp) ?? "", /Windows RDP/);

  const xrdpFallback = makeHost({
    protocol: "rdp",
    port: 3389,
    username: "ubuntu",
    credential_id: "cred-rdp",
    rdp_options: { server_type: "xrdp" },
  });
  assert.equal(hostSupportsSftp(xrdpFallback), true);
  assert.equal(getSftpUnsupportedReason(xrdpFallback), null);

  const xrdpDedicatedSsh = makeHost({
    protocol: "rdp",
    port: 3389,
    username: "",
    credential_id: "",
    rdp_options: {
      server_type: "xrdp",
      ssh_port: 2222,
      ssh_username: "ops",
      ssh_credential_id: "cred-key",
    },
  });
  assert.equal(hostSupportsSftp(xrdpDedicatedSsh), true);
  assert.equal(getSftpUnsupportedReason(xrdpDedicatedSsh), null);

  const xrdpDisabled = makeHost({
    protocol: "rdp",
    port: 3389,
    disable_sftp: true,
    rdp_options: { server_type: "xrdp", ssh_credential_id: "cred-key" },
  });
  assert.equal(hostSupportsSftp(xrdpDisabled), false);
  assert.match(getSftpUnsupportedReason(xrdpDisabled) ?? "", /停用 SFTP/);

  const xrdpNoAuth = makeHost({
    protocol: "rdp",
    port: 3389,
    username: "  ",
    credential_id: "",
    rdp_options: { server_type: "xrdp", ssh_credential_id: "  " },
  });
  assert.equal(hostSupportsSftp(xrdpNoAuth), false);
  assert.match(getSftpUnsupportedReason(xrdpNoAuth) ?? "", /SSH \/ SFTP 認證/);
});

test("viewsByHost isolates host A and host B state and per-host request sequences", () => {
  const seqMap = new Map<string, number>();
  const seqA1 = nextHostRequestSeq(seqMap, "hostA");
  const seqB1 = nextHostRequestSeq(seqMap, "hostB");
  const seqA2 = nextHostRequestSeq(seqMap, "hostA");

  assert.equal(isLatestHostRequestSeq(seqMap, "hostA", seqA1), false);
  assert.equal(isLatestHostRequestSeq(seqMap, "hostA", seqA2), true);
  assert.equal(isLatestHostRequestSeq(seqMap, "hostB", seqB1), true);

  let views: SftpViewsByHost = {};
  views = setHostViewLoading(views, "hostA", "/etc");
  views = setHostViewLoading(views, "hostB", "/var/log");

  views = applyHostListSuccess(views, "hostA", {
    path: "/etc",
    home_dir: "/home/alice",
    entries: [
      {
        name: "hosts",
        path: "/etc/hosts",
        size: 120,
        mode: "-rw-r--r--",
        mode_octal: "0644",
        mod_time: "2026-01-01T00:00:00Z",
        is_dir: false,
        is_symlink: false,
        link_target: "",
        link_is_dir: false,
      },
    ],
  });
  views = applyHostListError(views, "hostB", "permission denied");

  assert.equal(views.hostA.loading, false);
  assert.equal(views.hostA.error, null);
  assert.equal(views.hostA.currentPath, "/etc");
  assert.equal(views.hostA.entries.length, 1);

  assert.equal(views.hostB.loading, false);
  assert.equal(views.hostB.error, "permission denied");
  assert.equal(views.hostB.entries.length, 0);

  views = applyHostUnsupported(views, "hostB", "不支援");
  assert.equal(views.hostB.unsupported, true);
  assert.equal(views.hostA.unsupported, false);
  assert.equal(views.hostA.entries.length, 1);
});

test("conflict surface ownership transfers to sidebar or resolves fallback skip", () => {
  const mounted = new Set<string>(["sidebar", "popout-1"]);
  assert.equal(resolveConflictTargetSurface("popout-1", mounted), "popout-1");
  assert.equal(resolveConflictTargetSurface("popout-closed", mounted), "sidebar");
  assert.equal(resolveConflictTargetSurface("popout-1", new Set()), null);

  const prompt = { taskId: "t1", surfaceId: "popout-1", marker: "p" };

  // Unmounting an unrelated surface leaves prompt unchanged.
  const step0 = releaseSurfaceFromConflict(mounted, "popout-2", prompt);
  assert.equal(step0.nextConflictPrompt?.surfaceId, "popout-1");
  assert.equal(step0.fallbackResolvePrompt, null);

  // Unmounting owning popout transfers ownership to mounted sidebar.
  const step1 = releaseSurfaceFromConflict(mounted, "popout-1", prompt);
  assert.equal(step1.nextMountedSurfaces.has("popout-1"), false);
  assert.equal(step1.nextConflictPrompt?.surfaceId, "sidebar");
  assert.equal(step1.fallbackResolvePrompt, null);

  // Unmounting sidebar with no other fallback returns prompt for skip resolution.
  const step2 = releaseSurfaceFromConflict(
    step1.nextMountedSurfaces,
    "sidebar",
    step1.nextConflictPrompt
  );
  assert.equal(step2.nextMountedSurfaces.size, 0);
  assert.equal(step2.nextConflictPrompt, null);
  assert.equal(step2.fallbackResolvePrompt?.taskId, "t1");
});

test("edit sync and upload finish refresh helpers target viewsByHost regardless of activeHostId", () => {
  let views: SftpViewsByHost = {};
  views = applyHostListSuccess(views, "hostB", {
    path: "/srv/app",
    home_dir: "/home/ops",
    entries: [],
  });

  assert.deepEqual(shouldRefreshDirOnEditSync(views, "hostB", "/srv/app/config.yaml"), {
    shouldRefresh: true,
    targetDir: "/srv/app",
  });
  assert.deepEqual(shouldRefreshDirOnEditSync(views, "hostB", "/etc/nginx.conf"), {
    shouldRefresh: false,
    targetDir: "/etc",
  });
  assert.deepEqual(shouldRefreshDirOnEditSync(views, "hostA", "/srv/app/config.yaml"), {
    shouldRefresh: false,
    targetDir: "/srv/app",
  });

  assert.equal(shouldRefreshDirOnUploadFinish(views, "hostB", "/srv/app"), true);
  assert.equal(shouldRefreshDirOnUploadFinish(views, "hostB", "/tmp"), false);
  assert.equal(shouldRefreshDirOnUploadFinish(views, "hostA", "/srv/app"), false);
});
