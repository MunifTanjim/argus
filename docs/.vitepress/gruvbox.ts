// Code-block themes made from the Gruvbox palette in internal/theme/themes.yaml.
// The Shiki bundle in VitePress has no Gruvbox theme.
import type { ThemeRegistration } from "shiki";

type Colors = {
  bg: string;
  fg: string;
  dim: string;
  red: string;
  orange: string;
  yellow: string;
  green: string;
  aqua: string;
  blue: string;
  purple: string;
};

function make(name: string, type: "dark" | "light", c: Colors): ThemeRegistration {
  return {
    name,
    type,
    colors: { "editor.background": c.bg, "editor.foreground": c.fg },
    tokenColors: [
      { settings: { foreground: c.fg } },
      { scope: ["comment", "punctuation.definition.comment"], settings: { foreground: c.dim, fontStyle: "italic" } },
      { scope: ["string", "string.quoted", "markup.inline.raw"], settings: { foreground: c.green } },
      { scope: ["constant.numeric", "constant.language", "constant.character", "support.constant"], settings: { foreground: c.purple } },
      { scope: ["keyword", "storage", "storage.type", "keyword.control"], settings: { foreground: c.red } },
      { scope: ["keyword.operator", "punctuation.separator"], settings: { foreground: c.fg } },
      { scope: ["entity.name.function", "support.function", "meta.function-call"], settings: { foreground: c.green } },
      { scope: ["entity.name.type", "support.type", "entity.name.class"], settings: { foreground: c.yellow } },
      { scope: ["variable.parameter", "variable.other.readwrite", "variable"], settings: { foreground: c.blue } },
      { scope: ["entity.name.tag", "support.type.property-name", "meta.object-literal.key"], settings: { foreground: c.blue } },
      { scope: ["entity.other.attribute-name"], settings: { foreground: c.aqua } },
      { scope: ["variable.other.constant", "constant.other"], settings: { foreground: c.orange } },
      { scope: ["markup.heading", "entity.name.section"], settings: { foreground: c.yellow, fontStyle: "bold" } },
      { scope: ["markup.inserted"], settings: { foreground: c.green } },
      { scope: ["markup.deleted"], settings: { foreground: c.red } },
      { scope: ["support.function.builtin.shell", "entity.name.command"], settings: { foreground: c.aqua } },
    ],
  };
}

export const gruvboxDark = make("argus-gruvbox-dark", "dark", {
  bg: "#282828",
  fg: "#ebdbb2",
  dim: "#928374",
  red: "#fb4934",
  orange: "#fe8019",
  yellow: "#fabd2f",
  green: "#b8bb26",
  aqua: "#8ec07c",
  blue: "#83a598",
  purple: "#d3869b",
});

export const gruvboxLight = make("argus-gruvbox-light", "light", {
  bg: "#fbf1c7",
  fg: "#3c3836",
  dim: "#7c6f64",
  red: "#9d0006",
  orange: "#af3a03",
  yellow: "#b57614",
  green: "#79740e",
  aqua: "#427b58",
  blue: "#076678",
  purple: "#8f3f71",
});
