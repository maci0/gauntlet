// Preload for the zcode launcher (see ~/.local/bin/zcode).
//
// The ZCode CLI bundle loads its Keychain addon, @napi-rs/keyring, with a
// dynamic import. Node resolves that by walking up from the bundle's own
// location, and the copy shipped inside the desktop app sits on disk with no
// node_modules above it; NODE_PATH is not consulted for imports. Without the
// addon the CLI cannot read credentials saved in the macOS Keychain and stops
// with "System credential storage is unavailable". This maps the module name
// to the copy inside the app archive; Electron loads the native binary from
// the archive's unpacked directory.
const { registerHooks } = require("node:module");
const { pathToFileURL } = require("node:url");

if (typeof registerHooks === "function") {
  const loader = "/Applications/ZCode.app/Contents/Resources/app.asar/node_modules/@napi-rs/keyring/index.js";
  registerHooks({
    resolve(specifier, context, nextResolve) {
      if (specifier === "@napi-rs/keyring") {
        return { url: pathToFileURL(loader).href, format: "commonjs", shortCircuit: true };
      }
      return nextResolve(specifier, context);
    },
  });
}
