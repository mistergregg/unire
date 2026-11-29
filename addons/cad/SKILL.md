---
name: cad
description: PCB and CAD/CAM tools (KiCad kicad-cli, unire-kicad-check, headless FreeCAD freecadcmd). Use when the task involves PCBs, KiCad boards or schematics, DRC/ERC, Gerbers, footprints, STEP export, FreeCAD scripting, CNC milling or toolpaths.
---

# Electronics and CAD/CAM add-on

When to use: any task about circuit boards (KiCad) or CAD/CAM work (FreeCAD, STEP, CNC toolpaths).

The sandbox has PCB and CAD/CAM tools.

## Tools

- `kicad-cli pcb drc|export gerbers|export step` and `kicad-cli sch erc` - check and export KiCad boards. `unire-kicad-check <board.kicad_pcb>` runs DRC.
- `freecadcmd -c "<python>"` or `freecadcmd script.py` - headless FreeCAD (Python API) for STEP work and Path CAM toolpaths. Do not run `freecadcmd --version`: it crashes; use `FreeCAD.Version()` in Python.

## Limits

- No circuit simulation, no flight or physics simulation, no FEA.
- Gerbers and toolpaths need a check by the owner (fab house preview, a test cut) before they are used.
