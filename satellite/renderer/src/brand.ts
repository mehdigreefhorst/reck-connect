// The brand this build carries (satellite/scripts/brand.cjs, #373). Its
// texts are checked at build time to be safe inside HTML.

export interface Brand {
  /** The app's full name: window title, .app name. */
  productName: string;
  /** The name in sentences. */
  name: string;
  /** The shortest form: app bar, small windows. */
  shortName: string;
  wordmark: string[];
  /** Shown after the name in Settings; may be empty. */
  edition: string;
  /** Who makes it; empty shows no maker line. */
  maker: string;
  copyright: string;
  appId: string;
}

declare const __RECK_BRAND__: Brand;
declare const __RECK_BRAND_SPLASH__: string;

export const brand: Brand = __RECK_BRAND__;

/** Maker line and wordmark of the splash. */
export const brandSplashHead: string = __RECK_BRAND_SPLASH__;
