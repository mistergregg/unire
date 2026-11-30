#!/bin/sh
# Checks the 3D modelling add-on inside an image that has it. Run from the repo root.
set -e
E=experiments/hardware-pipeline/examples
openscad --version
CuraEngine help | head -n 3
admesh --version
python3 -c "import build123d, trimesh, numpy, PIL; print('build123d', build123d.__version__, 'trimesh', trimesh.__version__)"

kennel-enclosure $E/esp32/esp32.json /tmp/esp32
kennel-enclosure $E/pizero/pizero.json /tmp/pizero
python3 experiments/hardware-pipeline/check_enclosure.py --test

kennel-mesh-check /tmp/esp32/base.stl
kennel-stl-shot /tmp/esp32/base.stl /tmp/test_shot.png 600x500 && test -s /tmp/test_shot.png
kennel-slice /tmp/esp32/base.stl /tmp/esp32.gcode && test -s /tmp/esp32.gcode
kennel-slice --material pla /tmp/esp32/base.stl /tmp/esp32_pla.gcode && test -s /tmp/esp32_pla.gcode
kennel-slice --material tpu /tmp/esp32/lid.stl /tmp/esp32_tpu.gcode && test -s /tmp/esp32_tpu.gcode
kennel-3d info --material petg /tmp/esp32/base.stl
kennel-3d views /tmp/esp32/base.stl /tmp/views.png && test -s /tmp/views.png
python3 -c "import sys; from PIL import Image; Image.radial_gradient(sys.argv[1]).save(sys.argv[2])" L /tmp/pic.png
kennel-3d relief /tmp/pic.png /tmp/lith.stl --mode lithophane --res 60
kennel-3d info /tmp/lith.stl
python3 "$KENNEL_HARDWARE_HOME/gen_drone.py" $E/micro-quad/drone.json /tmp/quad
kennel-3d assemble /tmp/quad/assembly.json /tmp/quad_assembly.png && test -s /tmp/quad_assembly.png
kennel-3d dxf /tmp/quad/frame_plate.step /tmp/quad_frame.dxf && test -s /tmp/quad_frame.dxf
echo "3d-print add-on: all checks passed"
