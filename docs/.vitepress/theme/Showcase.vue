<script setup lang="ts">
import { ref, nextTick, onMounted, onBeforeUnmount } from "vue";
import { withBase } from "vitepress";
import TermBar from "./TermBar.vue";

// The TUI sits in a terminal window; the phone stands in front of its lower
// right corner. Click either one to open it in an overlay that fits the
// viewport; click anywhere or press Escape to close it. The large copy grows
// out of the small one and shrinks back into it.
type Which = "tui" | "app";
const open = ref<Which | null>(null);

const tuiSrc = withBase("/screenshots/demo-tui.mp4");
const appSrc = withBase("/screenshots/demo-app.mp4");

const root = ref<HTMLElement>();
const tuiBtn = ref<HTMLElement>();
const appBtn = ref<HTMLElement>();
const tuiVid = ref<HTMLVideoElement>();
const appVid = ref<HTMLVideoElement>();
const overlay = ref<HTMLElement>();
const bigEl = ref<HTMLElement>();
// Width / height of the opened video. The CSS sizes the large copy from it, so
// the layout is final before the large video loads.
const aspect = ref(1);
let reduce = false;
let busy = false;
// The small videos play only while the hero is on screen and no large copy is
// open.
let visible = false;
let observer: IntersectionObserver | undefined;

const EASE = "cubic-bezier(0.22, 0.61, 0.36, 1)";
const MS = 320;

onMounted(() => {
  reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  window.addEventListener("keydown", onKey);
  if (reduce || !root.value) return;
  observer = new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting;
    playSmall();
  });
  observer.observe(root.value);
});
onBeforeUnmount(() => {
  window.removeEventListener("keydown", onKey);
  observer?.disconnect();
});

function playSmall() {
  for (const v of [tuiVid.value, appVid.value]) {
    if (visible && !open.value) v?.play().catch(() => {});
    else v?.pause();
  }
}

function onKey(e: KeyboardEvent) {
  if (e.key === "Escape") close();
}

function small(w: Which) {
  return w === "tui"
    ? { box: tuiBtn.value, vid: tuiVid.value }
    : { box: appBtn.value, vid: appVid.value };
}

// The box and look of an element, as animation keyframe values. The zoom
// animates the real size, not a scale, so the 28px title bar keeps its size.
function look(el: HTMLElement): Keyframe {
  const r = el.getBoundingClientRect();
  const cs = getComputedStyle(el);
  return {
    left: `${r.left}px`,
    top: `${r.top}px`,
    width: `${r.width}px`,
    height: `${r.height}px`,
    borderRadius: cs.borderRadius,
    boxShadow: cs.boxShadow,
  };
}

// Undo the inline styles that show() puts on the small box.
function restore(box: HTMLElement) {
  box.style.visibility = "";
  box.style.transition = "";
  box.style.transform = "";
}

// Resolve when the video shows the frame at its current time, or after a short
// wait, so the large copy does not show an empty frame.
function seeked(v: HTMLVideoElement) {
  return new Promise<void>((resolve) => {
    const done = () => {
      clearTimeout(timer);
      v.removeEventListener("seeked", done);
      resolve();
    };
    const timer = setTimeout(done, 250);
    v.addEventListener("seeked", done);
  });
}

function zoom(el: HTMLElement, from: Keyframe, to: Keyframe, fill: FillMode) {
  el.style.position = "fixed";
  el.style.margin = "0";
  return el.animate([from, to], { duration: MS, easing: EASE, fill });
}

async function show(w: Which) {
  if (open.value) return;
  const { box, vid } = small(w);
  if (vid?.videoWidth) aspect.value = vid.videoWidth / vid.videoHeight;
  open.value = w;
  playSmall();
  await nextTick();
  const el = bigEl.value;
  const bg = overlay.value;
  if (!el || !bg || !box) return;
  const big = bigVideo(el);
  if (big) big.currentTime = vid?.currentTime ?? 0;
  if (reduce) return;
  busy = true;
  bg.style.visibility = "hidden";
  if (big) {
    await seeked(big);
    big.play().catch(() => {});
  }
  // The small phone is tilted. Keep it straight while the large copy is open,
  // so that the large copy grows from, and shrinks to, the same box.
  box.style.transition = "none";
  box.style.transform = "none";
  const from = look(box);
  const to = look(el);
  box.style.visibility = "hidden";
  bg.style.visibility = "";
  bg.animate([{ backgroundColor: "transparent" }, {}], {
    duration: MS,
    easing: EASE,
  });
  await zoom(el, from, to, "none").finished.catch(() => {});
  el.style.position = "";
  el.style.margin = "";
  busy = false;
}

async function close() {
  const w = open.value;
  if (!w || busy) return;
  const el = bigEl.value;
  const bg = overlay.value;
  const { box, vid } = small(w);
  // Continue the small video from where the large one is.
  const big = el && bigVideo(el);
  if (vid && big) vid.currentTime = big.currentTime;
  if (!reduce && el && bg && box) {
    busy = true;
    const from = look(el);
    const to = look(box);
    const fade = bg.animate([{}, { backgroundColor: "transparent" }], {
      duration: MS,
      easing: EASE,
      fill: "forwards",
    });
    const fg = zoom(el, from, to, "forwards");
    await Promise.all([fg.finished, fade.finished]).catch(() => {});
    busy = false;
  }
  if (box) restore(box);
  open.value = null;
  playSmall();
}

function bigVideo(el: HTMLElement) {
  return el instanceof HTMLVideoElement ? el : el.querySelector("video");
}
</script>

<template>
  <div ref="root" class="showcase">
    <button
      type="button"
      ref="tuiBtn"
      class="term"
      aria-label="Show the TUI larger"
      @click="show('tui')"
    >
      <TermBar />
      <video
        ref="tuiVid"
        :src="tuiSrc"
        loop
        muted
        playsinline
        preload="metadata"
      ></video>
    </button>
    <button
      type="button"
      ref="appBtn"
      class="phone"
      aria-label="Show the mobile app larger"
      @click="show('app')"
    >
      <video
        ref="appVid"
        :src="appSrc"
        loop
        muted
        playsinline
        preload="metadata"
      ></video>
    </button>
    <Teleport to="body">
      <div
        v-if="open"
        ref="overlay"
        class="ar-zoom"
        :style="{ '--ar-aspect': aspect }"
        role="dialog"
        :aria-label="open === 'tui' ? 'Argus TUI' : 'Argus mobile app'"
        @click="close"
      >
        <div v-if="open === 'tui'" ref="bigEl" class="term">
          <TermBar />
          <video :src="tuiSrc" loop muted playsinline></video>
        </div>
        <video
          v-else
          ref="bigEl"
          class="phone-big"
          :src="appSrc"
          loop
          muted
          playsinline
        ></video>
      </div>
    </Teleport>
  </div>
</template>
