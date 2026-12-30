// electron-builder.yml plus the brand of this build (RECK_BRAND, #373).
const { loadBrand } = require("./scripts/brand.cjs");

const brand = loadBrand();

module.exports = {
  extends: "./electron-builder.yml",
  appId: brand.appId,
  productName: brand.productName,
  copyright: brand.copyright,
  mac: {
    icon: brand.icon,
    extendInfo: {
      NSMicrophoneUsageDescription: `${brand.productName} needs microphone access so macOS Dictation ("voice-to-text") can transcribe speech into terminal panes.`,
    },
  },
  // `name` stays reck-connect-satellite: it is the key to the saved settings.
  extraMetadata: {
    description: `${brand.productName} — desktop control surface for Claude Code`,
    author: brand.maker || brand.name,
  },
};
