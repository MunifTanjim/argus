<script setup lang="ts">
import { ref, onMounted, onBeforeUnmount } from "vue";
import { useData, useRouter, withBase } from "vitepress";
import Showcase from "./Showcase.vue";

const installCmd = "curl -fsSL https://argus.muniftanjim.dev/install.sh | bash";
const { theme } = useData();
const github = theme.value.socialLinks.find((l) => l.icon === "github")!.link;

const copied = ref(false);
async function copyInstall() {
  try {
    await navigator.clipboard.writeText(installCmd);
    copied.value = true;
    setTimeout(() => (copied.value = false), 1500);
  } catch {}
}

const features = [
  {
    title: "multi-agent",
    color: "yellow",
    text: "Claude Code, Codex, Antigravity, OpenCode, and Pi sessions in one list.",
    link: "/getting-started/introduction",
  },
  {
    title: "zero-setup discovery",
    color: "aqua",
    text: "Finds agent sessions running on the machine automatically.",
    link: "/guide/single-machine",
  },
  {
    title: "watch & control",
    color: "green",
    text: "Live status, transcripts, and the session terminal. Spawn, rename, interrupt, or kill sessions and answer their prompts.",
    link: "/guide/tui",
  },
  {
    title: "multi-machine",
    color: "blue",
    text: "Collect sessions from many machines through one gateway and watch them all in one place.",
    link: "/guide/multi-machine",
  },
  {
    title: "end-to-end encryption",
    color: "purple",
    text: "The gateway relays only encrypted traffic. Locked mode limits access to approved devices.",
    link: "/guide/e2ee",
  },
  {
    title: "mobile app",
    color: "orange",
    text: "Android and iOS, with a push notification when a session needs you.",
    link: "/guide/mobile-app",
  },
];

const setups = [
  {
    title: "local",
    text: "Run argus in a terminal. It finds your agent sessions automatically.",
    link: "/guide/single-machine",
  },
  {
    title: "multi-machine",
    text: "Point every machine at one gateway and watch all of them in one TUI.",
    link: "/guide/multi-machine",
  },
  {
    title: "mobile",
    text: "Watch and control your sessions from your phone, with push notifications.",
    link: "/guide/mobile-app",
  },
];

// Single-key shortcuts, like the TUI. "/" (search) comes from VitePress.
const router = useRouter();
const shortcuts = [
  {
    key: "d",
    label: "docs",
    run: () => router.go(withBase("/getting-started/introduction")),
  },
  {
    key: "i",
    label: "install",
    run: () => router.go(withBase("/getting-started/installation")),
  },
  {
    key: "g",
    label: "github",
    run: () => window.open(github, "_blank", "noopener"),
  },
];
function onKey(e: KeyboardEvent) {
  if (e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented) return;
  const t = e.target as HTMLElement | null;
  if (t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)))
    return;
  if (document.querySelector(".VPLocalSearchBox")) return;
  shortcuts.find((s) => s.key === e.key)?.run();
}
onMounted(() => window.addEventListener("keydown", onKey));
onBeforeUnmount(() => window.removeEventListener("keydown", onKey));
</script>

<template>
  <div class="ar-home">
    <section class="hero">
      <div class="hero-text">
        <p class="hero-prompt"><span class="dim">$</span> argus</p>
        <h1 class="hero-title">
          Watch and control all your AI agents<span
            class="cursor"
            aria-hidden="true"
          ></span>
        </h1>
        <p class="hero-tagline">
          Use it in a terminal, across several machines, or from your phone.
        </p>
        <div class="install">
          <code><span class="dim">$</span> {{ installCmd }}</code>
          <button
            type="button"
            class="copy"
            @click="copyInstall"
            :aria-label="copied ? 'Copied' : 'Copy the install command'"
          >
            {{ copied ? "copied" : "copy" }}
          </button>
        </div>
        <div class="hero-actions">
          <a class="btn brand" :href="withBase('/getting-started/introduction')"
            >Get started</a
          >
          <a class="btn alt" :href="github" target="_blank" rel="noopener"
            >GitHub</a
          >
        </div>
      </div>
      <div class="hero-stage">
        <Showcase />
      </div>
    </section>

    <section class="block">
      <h2 class="rule"><span>features</span></h2>
      <div class="features">
        <a
          v-for="f in features"
          :key="f.title"
          class="feature"
          :style="{ '--c': `var(--ar-${f.color})` }"
          :href="withBase(f.link)"
        >
          <h3>{{ f.title }}</h3>
          <p>{{ f.text }}</p>
        </a>
      </div>
    </section>

    <section class="block">
      <h2 class="rule"><span>a closer look</span></h2>
      <div class="shots">
        <figure class="shot wide">
          <img
            :src="withBase('/screenshots/tui-session.webp')"
            alt="The TUI with a permission prompt that shows the file the agent wants to write"
            loading="lazy"
          />
          <figcaption>answer a permission prompt in the TUI</figcaption>
        </figure>
        <figure class="shot phone-shot">
          <img
            :src="withBase('/screenshots/app-changes.webp')"
            alt="The Changes tab of the mobile app with the diff of a new test file"
            loading="lazy"
          />
          <figcaption>review the changes</figcaption>
        </figure>
        <figure class="shot phone-shot">
          <img
            :src="withBase('/screenshots/app-live.webp')"
            alt="The mobile app with the live terminal of a session and a key bar"
            loading="lazy"
          />
          <figcaption>type into the terminal</figcaption>
        </figure>
      </div>
    </section>

    <section class="block">
      <h2 class="rule"><span>one binary, three setups</span></h2>
      <div class="setups">
        <a
          v-for="(s, i) in setups"
          :key="s.title"
          class="setup"
          :href="withBase(s.link)"
        >
          <span class="setup-n">{{ String(i + 1).padStart(2, "0") }}</span>
          <h3>{{ s.title }}</h3>
          <p>{{ s.text }}</p>
        </a>
      </div>
    </section>

    <section class="block">
      <h2 class="rule"><span>get started</span></h2>
      <div class="start">
        <pre><code><span class="dim"># install the latest release</span>
<span class="dim">$</span> {{ installCmd }}

<span class="dim"># open the TUI</span>
<span class="dim">$</span> argus</code></pre>
        <p>
          Prefer to build it yourself? Follow
          <a :href="withBase('/getting-started/installation#compile-from-source')">Compile from Source</a>
          in the
          <a :href="withBase('/getting-started/installation')">Installation</a>
          guide.
        </p>
      </div>
    </section>

    <div class="hints" aria-hidden="true">
      <span><kbd>/</kbd> search</span>
      <span v-for="s in shortcuts" :key="s.key"
        ><kbd>{{ s.key }}</kbd> {{ s.label }}</span
      >
    </div>
  </div>
</template>
