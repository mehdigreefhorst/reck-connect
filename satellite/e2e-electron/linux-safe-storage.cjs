// Test only: a Linux test box has no keychain, so the app would refuse to
// save its (mock) station token. Loaded before the app's own code.
const { app, safeStorage } = require("electron");
app.whenReady().then(() => safeStorage.setUsePlainTextEncryption(true));
