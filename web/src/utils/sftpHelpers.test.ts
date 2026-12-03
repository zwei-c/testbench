import test from "node:test";
import assert from "node:assert/strict";
import {
  clampMenuPosition,
  joinPosixPath,
  parentPosixPath,
  posixSingleQuote,
  validateRemoteEntryName,
} from "./sftpHelpers.ts";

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
