import DefaultTheme from "vitepress/theme";
import "@fontsource-variable/jetbrains-mono";
import "./custom.css";
import DemoVideo from "./DemoVideo.vue";
import ObfuscatedEmail from "./ObfuscatedEmail.vue";

export default {
  extends: DefaultTheme,
  enhanceApp({ app }) {
    app.component("DemoVideo", DemoVideo);
    app.component("ObfuscatedEmail", ObfuscatedEmail);
  },
};
