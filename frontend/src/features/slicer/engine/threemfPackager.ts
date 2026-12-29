import { zipSync, strToU8 } from "fflate";
import { md5Bytes } from "./md5";
import type { FilamentProfile, PlateSliceOutput, PrinterProfile, ProcessProfile } from "./types";

// Minimal valid 1x1 transparent PNG fallback when headless/WebGL thumbnail capture is unavailable.
const FALLBACK_PNG = new Uint8Array([
  0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
  0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
  0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
  0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
  0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
  0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
]);

function xmlEscape(s: string): string {
  return s
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

/**
 * Packages one or more sliced plates into a Bambu Studio / OrcaSlicer compatible `.gcode.3mf` archive.
 * Strictly compatible with InfoFlow's `agent/crates/bambulab/src/threemf.rs` (`inspect_3mf`).
 */
export function packageBambu3mf(
  plates: PlateSliceOutput[],
  printer: PrinterProfile,
  filaments: FilamentProfile[],
  process: ProcessProfile,
  thumbnails?: Map<number, Uint8Array>
): Uint8Array {
  const files: Record<string, Uint8Array> = {};

  files["[Content_Types].xml"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>` +
      `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
      `<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
      `<Default Extension="model" ContentType="application/vnd.ms-package.3dmanufacturing-3dmodel+xml"/>` +
      `<Default Extension="png" ContentType="image/png"/>` +
      `<Default Extension="gcode" ContentType="text/x.gcode"/>` +
      `<Default Extension="md5" ContentType="text/plain"/>` +
      `<Default Extension="json" ContentType="application/json"/>` +
      `<Default Extension="config" ContentType="text/xml"/>` +
      `</Types>`
  );

  files["_rels/.rels"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>` +
      `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
      `<Relationship Target="/3D/3dmodel.model" Id="rel-1" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/>` +
      `</Relationships>`
  );

  files["3D/3dmodel.model"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>` +
      `<model unit="millimeter" xml:lang="en-US" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02">` +
      `<metadata name="Application">InfoFlow Web Slicer</metadata>` +
      `<resources/>` +
      `<build/>` +
      `</model>`
  );

  const slicePlateXml: string[] = [];
  const modelSettingsXml: string[] = [];

  for (const plate of plates) {
    const num = plate.plateIndex + 1;
    const gcodeBytes = strToU8(plate.gcode);
    const gcodeMd5 = md5Bytes(gcodeBytes);
    const thumb = thumbnails?.get(plate.plateIndex) ?? FALLBACK_PNG;

    files[`Metadata/plate_${num}.gcode`] = gcodeBytes;
    files[`Metadata/plate_${num}.gcode.md5`] = strToU8(gcodeMd5);
    files[`Metadata/plate_${num}.png`] = thumb;

    const filamentIds = plate.stats.perFilament.map((f) => f.slot);
    const plateJson = {
      bbox_objects: plate.objectsMeta.map((o) => ({
        id: o.id,
        name: o.name,
        bbox: o.bbox,
      })),
      filament_ids: filamentIds,
      first_extruder: filamentIds[0] ?? 0,
      version: 2,
    };
    files[`Metadata/plate_${num}.json`] = strToU8(JSON.stringify(plateJson));

    const filXml = plate.stats.perFilament
      .map(
        (f) =>
          `    <filament id="${f.slot + 1}" tray_info_idx="" type="${xmlEscape(f.material)}" color="${xmlEscape(f.color)}" used_m="${(f.lengthMm / 1000).toFixed(3)}" used_g="${f.weightG.toFixed(2)}"/>`
      )
      .join("\n");

    slicePlateXml.push(
      `  <plate>\n` +
        `    <metadata key="index" value="${num}"/>\n` +
        `    <metadata key="printer_model_id" value="${xmlEscape(printer.modelCode)}"/>\n` +
        `    <metadata key="nozzle_diameters" value="${printer.nozzleDiameter}"/>\n` +
        `    <metadata key="prediction" value="${plate.stats.estimatedSeconds}"/>\n` +
        `    <metadata key="weight" value="${plate.stats.filamentWeightG.toFixed(2)}"/>\n` +
        `    <metadata key="gcode_file" value="Metadata/plate_${num}.gcode"/>\n` +
        `    <metadata key="thumbnail_file" value="Metadata/plate_${num}.png"/>\n` +
        `${filXml}\n` +
        `  </plate>`
    );

    const objEntries = plate.objectsMeta
      .map(
        (o) =>
          `  <object id="${o.id}"><metadata key="name" value="${xmlEscape(o.name)}"/></object>`
      )
      .join("\n");
    if (objEntries) modelSettingsXml.push(objEntries);
  }

  files["Metadata/slice_info.config"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>\n<config>\n${slicePlateXml.join("\n")}\n</config>\n`
  );

  files["Metadata/model_settings.config"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>\n<config>\n${modelSettingsXml.join("\n")}\n</config>\n`
  );

  files["Metadata/project_settings.config"] = strToU8(
    JSON.stringify(
      {
        generator: "InfoFlow Web Slicer",
        printer_model: printer.modelCode,
        nozzle_diameter: [printer.nozzleDiameter],
        layer_height: process.quality.layerHeight,
        initial_layer_print_height: process.quality.firstLayerHeight,
        wall_loops: process.strength.wallLoops,
        top_shell_layers: process.strength.topShellLayers,
        bottom_shell_layers: process.strength.bottomShellLayers,
        sparse_infill_density: `${process.strength.infillDensityPct}%`,
        sparse_infill_pattern: process.strength.infillPattern,
        enable_support: process.support.enabled ? "1" : "0",
        support_type: process.support.type,
        filament_type: filaments.map((f) => f.material),
        filament_colour: filaments.map((f) => f.color),
      },
      null,
      2
    )
  );

  return zipSync(files, { level: 6 });
}

export function packageFlashForgeOutput(
  plate: PlateSliceOutput,
  printer: PrinterProfile,
  filaments: FilamentProfile[],
  process: ProcessProfile,
  thumbnails?: Map<number, Uint8Array>
): { data: Uint8Array; filenameExt: ".gcode" | ".gcode.3mf"; mime: string } {
  if (printer.outputFormat === "gcode.3mf") {
    return {
      data: packageBambu3mf([plate], printer, filaments, process, thumbnails),
      filenameExt: ".gcode.3mf",
      mime: "application/vnd.ms-package.3dmanufacturing-3dmodel+xml",
    };
  }
  return {
    data: strToU8(plate.gcode),
    filenameExt: ".gcode",
    mime: "text/x-gcode",
  };
}
