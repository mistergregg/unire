---
name: 3d-print
description: 3D modelling, mesh checks and slicing tools (build123d, OpenSCAD, trimesh, CuraEngine, unire-3d, unire-enclosure, unire-slice). Use when the task involves 3D models, printable parts, STL/STEP/3MF files, enclosures, brackets, drone frames, OpenSCAD or build123d, meshes, slicing, G-code, filament or lithophanes.
---

# 3D modelling add-on

When to use: any task about designing, checking or slicing parts for 3D printing.

The sandbox has 3D design tools. Work in millimetres, write models as code you can rerun, and look at every model you make.

## Tools

- Python with build123d (B-Rep CAD, STEP/STL export), trimesh, numpy and pillow; OpenSCAD for CSG. Write the model as a script, export STL (and STEP for CAD).
- `unire-3d info <model> [--bed 220x220x250] [--material pla|petg|tpu|abs|cf-nylon|cf]` - size, watertight, bed fit, thin parts, overhang share, weight. Run it on every part.
- `unire-3d views <model> <out.png>` - front/side/top/iso sheet. Open the PNG and look at it, then `unire share` it with the owner.
- `unire-3d fix|scale|convert` - repair a mesh, scale it (`--max-dim`, `--factor`, `--x`/`--y`/`--z`), turn STEP/OBJ/3MF into STL.
- `unire-3d relief <image> <out.stl> [--mode lithophane]` - a picture as a relief or lithophane (a heightmap, not a full 3D model).
- `unire-3d assemble <assembly.json> <out.png>` and `unire-3d dxf <model> <out.dxf>` - multi-part fit and collision check; 2D cut profile for laser or CNC.
- `unire-enclosure <board.json> <outdir>` - two-part electronics enclosure; `unire-mesh-check <stl>` - mesh validity.
- `unire-slice <model.stl> <out.gcode> [--material pla|petg|tpu] [--infill N]` - CuraEngine slice with a generic printer: use it for time and filament estimates only.

## Limits to tell the owner

- Organic or sculpted shapes from a photo are not possible here; a photo plus real measurements works for simple geometric parts.
- The G-code is not for their printer: they should slice the STL in their own slicer.
- Nothing is checked physically, so say a first print is a test fit.
- Never send anything to a printer.
