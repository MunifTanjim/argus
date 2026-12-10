import 'package:flutter/material.dart';

import 'palette.dart';
import 'palettes.g.dart';

export 'palettes.g.dart';

/// Identifies a selectable palette family.
enum ArgusPaletteId {
  gruvbox,
  catppuccin,
  tokyoNight,
  nord,
  solarized,
  kanagawa,
}

/// A user-chosen accent hue. [paletteDefault] keeps the palette's own accent.
enum AccentChoice {
  paletteDefault,
  red,
  orange,
  yellow,
  green,
  aqua,
  blue,
  purple,
}

/// The palette for [id] in brightness [b].
ArgusPalette paletteFor(ArgusPaletteId id, Brightness b) {
  final dark = b == Brightness.dark;
  return switch (id) {
    ArgusPaletteId.gruvbox => dark ? gruvboxDark : gruvboxLight,
    ArgusPaletteId.catppuccin => dark ? catppuccinMocha : catppuccinLatte,
    ArgusPaletteId.tokyoNight => dark ? tokyoNight : tokyoNightDay,
    ArgusPaletteId.nord => dark ? nord : nordLight,
    ArgusPaletteId.solarized => dark ? solarizedDark : solarizedLight,
    ArgusPaletteId.kanagawa => dark ? kanagawaWave : kanagawaLotus,
  };
}

/// The hue of [p] that [c] picks, or null to keep the palette's own accent.
Color? accentColor(ArgusPalette p, AccentChoice c) => switch (c) {
  AccentChoice.paletteDefault => null,
  AccentChoice.red => p.red,
  AccentChoice.orange => p.orange,
  AccentChoice.yellow => p.yellow,
  AccentChoice.green => p.green,
  AccentChoice.aqua => p.aqua,
  AccentChoice.blue => p.blue,
  AccentChoice.purple => p.purple,
};
