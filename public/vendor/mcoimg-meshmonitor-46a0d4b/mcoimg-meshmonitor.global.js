var MCOImgMeshMonitor = (() => {
  var __defProp = Object.defineProperty;
  var __getOwnPropDesc = Object.getOwnPropertyDescriptor;
  var __getOwnPropNames = Object.getOwnPropertyNames;
  var __hasOwnProp = Object.prototype.hasOwnProperty;
  var __defNormalProp = (obj, key, value) => key in obj ? __defProp(obj, key, { enumerable: true, configurable: true, writable: true, value }) : obj[key] = value;
  var __export = (target, all) => {
    for (var name in all)
      __defProp(target, name, { get: all[name], enumerable: true });
  };
  var __copyProps = (to, from, except, desc) => {
    if (from && typeof from === "object" || typeof from === "function") {
      for (let key of __getOwnPropNames(from))
        if (!__hasOwnProp.call(to, key) && key !== except)
          __defProp(to, key, { get: () => from[key], enumerable: !(desc = __getOwnPropDesc(from, key)) || desc.enumerable });
    }
    return to;
  };
  var __toCommonJS = (mod) => __copyProps(__defProp({}, "__esModule", { value: true }), mod);
  var __publicField = (obj, key, value) => __defNormalProp(obj, typeof key !== "symbol" ? key + "" : key, value);

  // entry.ts
  var entry_exports = {};
  __export(entry_exports, {
    MCO_V4_DEFAULT_LIMITS: () => MCO_V4_DEFAULT_LIMITS,
    McoImageV3CodecError: () => McoImageV3CodecError,
    McoImageV3InvalidInputError: () => McoImageV3InvalidInputError,
    McoImageV3InvalidPayloadError: () => McoImageV3InvalidPayloadError,
    McoImageV4CodecError: () => McoImageV4CodecError,
    McoImageV4InvalidPayloadError: () => McoImageV4InvalidPayloadError,
    McoImageV4TooLargeError: () => McoImageV4TooLargeError,
    McoImageV4UnsupportedFormatError: () => McoImageV4UnsupportedFormatError,
    collectV4Captions: () => collectV4Captions,
    decodeV3Text: () => decodeV3Text,
    decodeV4Text: () => decodeV4Text,
    dumpV4: () => dumpV4,
    paintMcoImageV4: () => paintMcoImageV4,
    v3ToRgba: () => v3ToRgba
  });

  // ../meshmonitor-src/src/utils/mcoImage/v3/constants.ts
  var PaletteProfile = {
    mono: 0,
    master4: 1,
    master8: 2,
    master16: 3,
    master32: 4,
    master64: 5,
    grayscale16: 6,
    grayscale32: 7,
    grayscale8: 8,
    dynamicGlobal8: 9,
    dynamicGlobal16: 10,
    dynamicGlobal32: 11,
    dynamicGlobal64: 12,
    dynamicGlobal128: 13,
    dynamicGlobal256: 14,
    dynamicGlobal512: 15
  };
  var PaletteProfileName = [
    "mono",
    "master4",
    "master8",
    "master16",
    "master32",
    "master64",
    "grayscale16",
    "grayscale32",
    "grayscale8",
    "dynamicGlobal8",
    "dynamicGlobal16",
    "dynamicGlobal32",
    "dynamicGlobal64",
    "dynamicGlobal128",
    "dynamicGlobal256",
    "dynamicGlobal512"
  ];
  var ScanMode = { h: 0, v: 1, s: 2, sv: 3 };
  var ScanModeName = ["h", "v", "s", "sv"];
  var McoImageV3Container = {
    block: 0,
    compactBlock: 1,
    boundsBlock: 2,
    compactBoundsBlock: 3,
    regions: 4,
    compactRegionsStream: 5,
    solidBackground: 6,
    solidRects: 7
  };
  var McoImageV3ContainerName = [
    "block",
    "compactBlock",
    "boundsBlock",
    "compactBoundsBlock",
    "regions",
    "compactRegionsStream",
    "solidBackground",
    "solidRects"
  ];
  var McoImageV3BlockAlgorithm = {
    rawGlobal: 0,
    rawLocal: 1,
    compactRle: 2,
    compactSparse: 3,
    biColorMask: 4,
    rowRepeat: 5,
    lzPixels: 6,
    quadtree: 7,
    bitplanes: 8,
    adaptiveBitplanes: 9,
    directBitplanes: 10,
    compactRowDelta: 11,
    directRowDelta: 12,
    rowDelta: 13,
    varUintRle: 14,
    varUintSparse: 15
  };
  var McoImageV3BlockAlgorithmName = [
    "rawGlobal",
    "rawLocal",
    "compactRle",
    "compactSparse",
    "biColorMask",
    "rowRepeat",
    "lzPixels",
    "quadtree",
    "bitplanes",
    "adaptiveBitplanes",
    "directBitplanes",
    "compactRowDelta",
    "directRowDelta",
    "rowDelta",
    "varUintRle",
    "varUintSparse"
  ];
  var TRANSPARENT_FLAG = 128;
  var IMPLICIT_WHITE_BACKGROUND_FLAG = 64;
  var SCAN_SHIFT = 4;
  var SCAN_MASK = 48;
  var PROFILE_MASK = 15;
  var DIMENSION_MODE_SQUARE64 = 0;
  var DIMENSION_MODE_SMALL32 = 1;
  var DIMENSION_MODE_MEDIUM64 = 2;
  var DIMENSION_MODE_EXTENDED = 3;
  var CONTAINER_CONTEXT_CONTAINER_SHIFT = 5;
  var CONTAINER_CONTEXT_MASK = 31;
  var MIN_SIZE = 1;
  var MAX_SIZE = 256;
  var MAX_REGIONS = 32;
  var MIN_LZ_MATCH_LENGTH = 3;
  var HYBRID_COMMON_REGION_ALGORITHM_MARKER = 31;
  var LOCAL_PALETTE_DESCRIPTOR_BITS = 2;
  var LOCAL_PALETTE_SMALL_LENGTH_LIMIT = 64;
  var LOCAL_PALETTE_MEDIUM_LENGTH_LIMIT = 128;
  var LOCAL_PALETTE_DESCRIPTOR_BITMAP = 0;
  var LOCAL_PALETTE_DESCRIPTOR_SORTED_DELTA = 1;
  var LOCAL_PALETTE_DESCRIPTOR_RANGE_RUNS = 2;
  var LOCAL_PALETTE_DESCRIPTOR_BANK_BITMAPS = 3;
  var LOCAL_PALETTE_BANK_DESCRIPTOR_BITMAPS = 0;
  var LOCAL_PALETTE_BANK_DESCRIPTOR_ORDERED_8X64 = 1;
  var ROW_DELTA_OP_BITS = 2;
  var ROW_DELTA_OP_RAW = 0;
  var ROW_DELTA_OP_REPEAT = 1;
  var ROW_DELTA_OP_INDEXED = 2;
  var ROW_DELTA_OP_EXTENDED = 3;
  var ROW_DELTA_EXTENDED_BITS = 2;
  var ROW_DELTA_EXTENDED_MASK = 0;
  var ROW_DELTA_EXTENDED_SEGMENTS = 1;
  var ROW_DELTA_EXTENDED_SAME_SCALAR_MASK = 2;
  var ROW_DELTA_EXTENDED_REPEAT_RUN = 3;
  var COMPACT_ROW_DELTA_OP_BITS = 3;
  var COMPACT_ROW_DELTA_OP_REPEAT = 0;
  var COMPACT_ROW_DELTA_OP_RAW = 1;
  var COMPACT_ROW_DELTA_OP_INDEXED = 2;
  var COMPACT_ROW_DELTA_OP_SAME_SCALAR = 3;
  var COMPACT_ROW_DELTA_OP_SEGMENTS = 4;
  var COMPACT_ROW_DELTA_OP_TRIMMED_MASK = 5;
  var COMPACT_ROW_DELTA_OP_REPEAT_RUN = 6;
  var COMPACT_ROW_DELTA_OP_PREDICTED = 7;
  var ROW_DELTA_PREDICTOR_SAME = 0;
  var ROW_DELTA_PREDICTOR_LEFT = 1;
  var ROW_DELTA_PREDICTOR_RIGHT = 2;
  var SUBTYPE_VERSION = 19;
  var TEXT_PREFIX = "im3:";

  // ../meshmonitor-src/src/utils/mcoImage/v3/errors.ts
  var McoImageV3CodecError = class extends Error {
    constructor(message) {
      super(message);
      this.name = "McoImageV3CodecError";
      Object.setPrototypeOf(this, new.target.prototype);
    }
  };
  var McoImageV3InvalidPayloadError = class extends McoImageV3CodecError {
    constructor(message) {
      super(message);
      this.name = "McoImageV3InvalidPayloadError";
    }
  };
  var McoImageV3InvalidInputError = class extends McoImageV3CodecError {
    constructor(message) {
      super(message);
      this.name = "McoImageV3InvalidInputError";
    }
  };

  // ../meshmonitor-src/src/utils/mcoImage/v3/palettes.ts
  var DynamicGlobalIndices = Object.freeze({
    [PaletteProfile.dynamicGlobal8]: Object.freeze([0, 83, 63, 91, 210, 283, 401, 484]),
    [PaletteProfile.dynamicGlobal16]: Object.freeze([0, 84, 63, 100, 118, 155, 191, 210, 246, 292, 310, 338, 411, 447, 492, 511]),
    [PaletteProfile.dynamicGlobal32]: Object.freeze([0, 18, 85, 63, 64, 82, 91, 118, 128, 155, 173, 182, 201, 210, 237, 255, 265, 283, 310, 319, 320, 347, 374, 383, 393, 411, 429, 447, 448, 457, 475, 511]),
    [PaletteProfile.dynamicGlobal64]: Object.freeze([0, 9, 18, 27, 36, 45, 54, 63, 64, 73, 82, 91, 100, 109, 118, 127, 128, 137, 146, 155, 164, 173, 182, 191, 192, 201, 210, 219, 228, 237, 246, 255, 256, 265, 274, 283, 292, 301, 310, 319, 320, 329, 338, 347, 356, 365, 374, 383, 384, 393, 402, 411, 420, 429, 438, 447, 448, 457, 466, 475, 484, 493, 502, 511]),
    [PaletteProfile.dynamicGlobal128]: Object.freeze([0, 9, 18, 27, 36, 45, 54, 63, 64, 73, 82, 91, 100, 109, 118, 127, 128, 137, 146, 155, 164, 173, 182, 191, 192, 201, 210, 219, 228, 237, 246, 255, 256, 265, 274, 283, 292, 301, 310, 319, 320, 329, 338, 347, 356, 365, 374, 383, 384, 393, 402, 411, 420, 429, 438, 447, 448, 457, 466, 475, 484, 493, 502, 511, 1, 2, 3, 4, 5, 6, 7, 8, 10, 11, 12, 13, 14, 15, 16, 17, 19, 20, 21, 22, 23, 24, 25, 26, 28, 29, 30, 31, 32, 33, 34, 35, 37, 38, 39, 40, 41, 42, 43, 44, 46, 47, 48, 49, 50, 51, 52, 53, 55, 56, 57, 58, 59, 60, 61, 62, 65, 66, 67, 68, 69, 70, 71, 72]),
    [PaletteProfile.dynamicGlobal256]: Object.freeze([0, 9, 18, 27, 36, 45, 54, 63, 64, 73, 82, 91, 100, 109, 118, 127, 128, 137, 146, 155, 164, 173, 182, 191, 192, 201, 210, 219, 228, 237, 246, 255, 256, 265, 274, 283, 292, 301, 310, 319, 320, 329, 338, 347, 356, 365, 374, 383, 384, 393, 402, 411, 420, 429, 438, 447, 448, 457, 466, 475, 484, 493, 502, 511, 1, 2, 3, 4, 5, 6, 7, 8, 10, 11, 12, 13, 14, 15, 16, 17, 19, 20, 21, 22, 23, 24, 25, 26, 28, 29, 30, 31, 32, 33, 34, 35, 37, 38, 39, 40, 41, 42, 43, 44, 46, 47, 48, 49, 50, 51, 52, 53, 55, 56, 57, 58, 59, 60, 61, 62, 65, 66, 67, 68, 69, 70, 71, 72, 74, 75, 76, 77, 78, 79, 80, 81, 83, 84, 85, 86, 87, 88, 89, 90, 92, 93, 94, 95, 96, 97, 98, 99, 101, 102, 103, 104, 105, 106, 107, 108, 110, 111, 112, 113, 114, 115, 116, 117, 119, 120, 121, 122, 123, 124, 125, 126, 129, 130, 131, 132, 133, 134, 135, 136, 138, 139, 140, 141, 142, 143, 144, 145, 147, 148, 149, 150, 151, 152, 153, 154, 156, 157, 158, 159, 160, 161, 162, 163, 165, 166, 167, 168, 169, 170, 171, 172, 174, 175, 176, 177, 178, 179, 180, 181, 183, 184, 185, 186, 187, 188, 189, 190, 193, 194, 195, 196, 197, 198, 199, 200, 202, 203, 204, 205, 206, 207, 208, 209, 211, 212, 213, 214, 215, 216, 217, 218]),
    [PaletteProfile.dynamicGlobal512]: Object.freeze([0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40, 41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59, 60, 61, 62, 63, 64, 65, 66, 67, 68, 69, 70, 71, 72, 73, 74, 75, 76, 77, 78, 79, 80, 81, 82, 83, 84, 85, 86, 87, 88, 89, 90, 91, 92, 93, 94, 95, 96, 97, 98, 99, 100, 101, 102, 103, 104, 105, 106, 107, 108, 109, 110, 111, 112, 113, 114, 115, 116, 117, 118, 119, 120, 121, 122, 123, 124, 125, 126, 127, 128, 129, 130, 131, 132, 133, 134, 135, 136, 137, 138, 139, 140, 141, 142, 143, 144, 145, 146, 147, 148, 149, 150, 151, 152, 153, 154, 155, 156, 157, 158, 159, 160, 161, 162, 163, 164, 165, 166, 167, 168, 169, 170, 171, 172, 173, 174, 175, 176, 177, 178, 179, 180, 181, 182, 183, 184, 185, 186, 187, 188, 189, 190, 191, 192, 193, 194, 195, 196, 197, 198, 199, 200, 201, 202, 203, 204, 205, 206, 207, 208, 209, 210, 211, 212, 213, 214, 215, 216, 217, 218, 219, 220, 221, 222, 223, 224, 225, 226, 227, 228, 229, 230, 231, 232, 233, 234, 235, 236, 237, 238, 239, 240, 241, 242, 243, 244, 245, 246, 247, 248, 249, 250, 251, 252, 253, 254, 255, 256, 257, 258, 259, 260, 261, 262, 263, 264, 265, 266, 267, 268, 269, 270, 271, 272, 273, 274, 275, 276, 277, 278, 279, 280, 281, 282, 283, 284, 285, 286, 287, 288, 289, 290, 291, 292, 293, 294, 295, 296, 297, 298, 299, 300, 301, 302, 303, 304, 305, 306, 307, 308, 309, 310, 311, 312, 313, 314, 315, 316, 317, 318, 319, 320, 321, 322, 323, 324, 325, 326, 327, 328, 329, 330, 331, 332, 333, 334, 335, 336, 337, 338, 339, 340, 341, 342, 343, 344, 345, 346, 347, 348, 349, 350, 351, 352, 353, 354, 355, 356, 357, 358, 359, 360, 361, 362, 363, 364, 365, 366, 367, 368, 369, 370, 371, 372, 373, 374, 375, 376, 377, 378, 379, 380, 381, 382, 383, 384, 385, 386, 387, 388, 389, 390, 391, 392, 393, 394, 395, 396, 397, 398, 399, 400, 401, 402, 403, 404, 405, 406, 407, 408, 409, 410, 411, 412, 413, 414, 415, 416, 417, 418, 419, 420, 421, 422, 423, 424, 425, 426, 427, 428, 429, 430, 431, 432, 433, 434, 435, 436, 437, 438, 439, 440, 441, 442, 443, 444, 445, 446, 447, 448, 449, 450, 451, 452, 453, 454, 455, 456, 457, 458, 459, 460, 461, 462, 463, 464, 465, 466, 467, 468, 469, 470, 471, 472, 473, 474, 475, 476, 477, 478, 479, 480, 481, 482, 483, 484, 485, 486, 487, 488, 489, 490, 491, 492, 493, 494, 495, 496, 497, 498, 499, 500, 501, 502, 503, 504, 505, 506, 507, 508, 509, 510, 511])
  });
  function isDynamicProfile(profile) {
    return profile >= PaletteProfile.dynamicGlobal8 && profile <= PaletteProfile.dynamicGlobal512;
  }
  function isGrayscaleProfile(profile) {
    return profile === PaletteProfile.grayscale8 || profile === PaletteProfile.grayscale16 || profile === PaletteProfile.grayscale32;
  }
  function paletteSize(profile) {
    switch (profile) {
      case PaletteProfile.mono:
        return 2;
      case PaletteProfile.master4:
        return 4;
      case PaletteProfile.master8:
      case PaletteProfile.grayscale8:
      case PaletteProfile.dynamicGlobal8:
        return 8;
      case PaletteProfile.master16:
      case PaletteProfile.grayscale16:
      case PaletteProfile.dynamicGlobal16:
        return 16;
      case PaletteProfile.master32:
      case PaletteProfile.grayscale32:
      case PaletteProfile.dynamicGlobal32:
        return 32;
      case PaletteProfile.master64:
      case PaletteProfile.dynamicGlobal64:
        return 64;
      case PaletteProfile.dynamicGlobal128:
        return 128;
      case PaletteProfile.dynamicGlobal256:
        return 256;
      case PaletteProfile.dynamicGlobal512:
        return 512;
      default:
        throw new McoImageV3InvalidPayloadError(`Unknown MCOimg v3 profile ${profile}`);
    }
  }
  function globalBits(profile) {
    switch (profile) {
      case PaletteProfile.mono:
        return 1;
      case PaletteProfile.master4:
        return 2;
      case PaletteProfile.master8:
      case PaletteProfile.grayscale8:
      case PaletteProfile.dynamicGlobal8:
        return 3;
      case PaletteProfile.master16:
      case PaletteProfile.grayscale16:
      case PaletteProfile.dynamicGlobal16:
        return 4;
      case PaletteProfile.master32:
      case PaletteProfile.grayscale32:
      case PaletteProfile.dynamicGlobal32:
        return 5;
      case PaletteProfile.master64:
      case PaletteProfile.dynamicGlobal64:
        return 6;
      case PaletteProfile.dynamicGlobal128:
        return 7;
      case PaletteProfile.dynamicGlobal256:
        return 8;
      case PaletteProfile.dynamicGlobal512:
        return 9;
      default:
        throw new McoImageV3InvalidPayloadError(`Unknown MCOimg v3 profile ${profile}`);
    }
  }
  function profileFromId(id) {
    if (!Number.isInteger(id) || id < 0 || id >= PaletteProfileName.length) {
      throw new McoImageV3InvalidPayloadError(`Unknown MCOimg v3 profile ${id}`);
    }
    return id;
  }
  function dynamicProfilePalette(profile) {
    const indices = DynamicGlobalIndices[profile];
    if (!indices) throw new McoImageV3InvalidPayloadError("Not a dynamic palette profile");
    return Array.from(indices);
  }
  function globalIndexForProfileRef(profile, ref) {
    if (!Number.isInteger(ref) || ref < 0 || ref >= paletteSize(profile)) {
      throw new McoImageV3InvalidPayloadError("Palette reference out of range");
    }
    if (!isDynamicProfile(profile)) return ref;
    return DynamicGlobalIndices[profile][ref];
  }
  function colorFromProfileRef(profile, ref) {
    return globalIndexForProfileRef(profile, ref);
  }
  function whiteIndexFor(_profile) {
    return 0;
  }
  var PALETTE_RGB = Object.freeze({
    0: Object.freeze([16777215, 0]),
    1: Object.freeze([16777215, 12632256, 5658198, 0]),
    2: Object.freeze([16777215, 9276813, 0, 16655360, 15847680, 4702208, 4024831, 7930111]),
    3: Object.freeze([16777215, 10790052, 0, 13704705, 6426113, 16745472, 8077312, 15847680, 9468930, 4304896, 2649600, 8379647, 15103, 8854, 6947043, 3080292]),
    4: Object.freeze([16777215, 11776947, 6710886, 0, 16756899, 16733505, 16655360, 6426113, 16757603, 16745472, 12936705, 9324800, 16113243, 15847680, 11902210, 7891202, 9820790, 4702208, 2649600, 1920768, 12907007, 115711, 232888, 93583, 7706367, 15103, 143050, 8854, 14136063, 11700223, 8732159, 3080292]),
    5: Object.freeze([16777215, 14277081, 11776947, 9079690, 7303023, 5197647, 2368548, 0, 16756899, 16751241, 16733505, 16655360, 13704705, 9508096, 6426113, 4524544, 16757603, 16754773, 16749363, 16745472, 14972417, 12936705, 9324800, 8077312, 16246130, 16113243, 15847680, 14663938, 13349121, 11902210, 9468930, 7891202, 12052123, 9820790, 7195979, 4702208, 4304896, 3576833, 2649600, 1920768, 12907007, 11266559, 8379647, 115711, 46830, 109279, 232888, 93583, 9546495, 7706367, 3892479, 15103, 144353, 143050, 75952, 8854, 14136063, 11700223, 10118655, 8732159, 7930111, 6882013, 5439919, 3080292]),
    6: Object.freeze([16777215, 15658734, 14540253, 13421772, 12303291, 11184810, 10066329, 8947848, 7829367, 6710886, 5592405, 4473924, 3355443, 2236962, 1118481, 0]),
    7: Object.freeze([16777215, 16250871, 15724527, 15132390, 14606046, 14079702, 13553358, 12961221, 12434877, 11908533, 11382189, 10855845, 10263708, 9737364, 9211020, 8684676, 8092539, 7566195, 7039851, 6513507, 5921370, 5395026, 4868682, 4342338, 3750201, 3223857, 2697513, 2171169, 1579032, 1052688, 526344, 0]),
    8: Object.freeze([16777215, 14408667, 11974326, 9539985, 7171437, 4737096, 2368548, 0])
  });
  var DYNAMIC_GLOBAL512_RGB = Object.freeze([16777215, 15848371, 14134915, 12289885, 10183486, 8145197, 6173471, 4268310, 2429195, 14277081, 16772581, 16770515, 16767174, 16305343, 16039845, 15448207, 14723460, 13801339, 11776947, 16766688, 16768200, 16773816, 13495503, 13233904, 13557242, 14734068, 15388643, 9079690, 14999726, 13289347, 11184479, 9014083, 7172404, 5461545, 3816478, 2302998, 7303023, 16773560, 16769162, 16042333, 14528311, 12882724, 10318104, 7622671, 4796424, 5197647, 12186600, 8576463, 5161909, 2598039, 1475705, 942940, 541759, 206370, 2368548, 16040104, 15178620, 13923927, 12146238, 9846061, 7482146, 5184536, 2821645, 0, 16756899, 16446440, 15721426, 14864825, 13877154, 12757383, 11178095, 9270876, 7298121, 16751241, 16769218, 16040607, 14656894, 13142370, 11168585, 8540218, 5977386, 3481627, 16733505, 9276813, 10790052, 6710886, 16727844, 16661021, 16659478, 16658190, 16656647, 16655360, 16327424, 15999744, 15671808, 15343872, 15016193, 14688257, 14360321, 14032641, 13704705, 13245697, 12786689, 12327681, 11868673, 11344128, 10885120, 10426112, 9967104, 9508096, 9180160, 8852224, 8459008, 8131072, 7803137, 7475201, 7081985, 6754049, 6426113, 6229505, 6032641, 5770497, 5573633, 5377024, 5180160, 4918016, 4721152, 4524544, 16757603, 16757345, 16757088, 16756574, 16756317, 16756059, 16755802, 16755288, 16755031, 16754773, 16754257, 16753485, 16752970, 16752454, 16751682, 16751166, 16750651, 16749879, 16749363, 16748845, 16748584, 16748066, 16747548, 16747287, 16746769, 16746251, 16745990, 16745472, 16548352, 16351488, 16154368, 15957504, 15760385, 15563521, 15366401, 15169537, 14972417, 14775297, 14512641, 14315777, 14053121, 13856001, 13593345, 13396481, 13133825, 12936705, 12542721, 12148737, 11754497, 11360513, 10900992, 10507008, 10112768, 9718784, 9324800, 9193472, 9062144, 8930816, 8799488, 8602624, 8471296, 8339968, 8208640, 8077312, 16246130, 16245871, 16245613, 16180074, 16179816, 16179557, 16179299, 16113760, 16113502, 16113243, 16112977, 16046919, 16046653, 15980595, 15980328, 15914270, 15914004, 15847946, 15847680, 15716096, 15584512, 15453185, 15321601, 15190017, 15058433, 14927106, 14795522, 14663938, 14532354, 14400770, 14203906, 14072322, 13940737, 13809153, 13612289, 13480705, 13349121, 13217537, 13020417, 12888577, 12691457, 12559874, 12362754, 12230914, 12033794, 11902210, 11639042, 11376130, 11112962, 10849794, 10521346, 10258178, 9995010, 9732098, 9468930, 9271810, 9140226, 8943106, 8745986, 8614146, 8417026, 8219906, 8088322, 7891202, 12052123, 11789719, 11527059, 11330191, 11067787, 10805126, 10542722, 10345854, 10083194, 9820790, 9558385, 9230188, 8967784, 8639587, 8377182, 8048985, 7786581, 7458384, 7195979, 6933571, 6670906, 6342962, 6080298, 5817889, 5555225, 5227281, 4964616, 4702208, 4636160, 4635648, 4569856, 4503808, 4503296, 4437248, 4371456, 4370944, 4304896, 4238592, 4172288, 4040448, 3974144, 3907585, 3841281, 3709441, 3643137, 3576833, 3444737, 3378177, 3245825, 3179265, 3047168, 2980608, 2848256, 2781696, 2649600, 2583296, 2516736, 2384896, 2318336, 2252032, 2185472, 2053632, 1987072, 1920768, 12907007, 12710143, 12513279, 12381951, 12185087, 11988479, 11791615, 11660287, 11463423, 11266559, 10938623, 10610431, 10282495, 9954303, 9691903, 9363711, 9035775, 8707583, 8379647, 7461375, 6543103, 5625087, 4706815, 3788543, 2870271, 1952255, 1033983, 115711, 115453, 114939, 114681, 114167, 48374, 47860, 47602, 47088, 46830, 46572, 46059, 45801, 45543, 110566, 110308, 110050, 109537, 109279, 108507, 107734, 172242, 171470, 170697, 169925, 234433, 233660, 232888, 231859, 231087, 164522, 163750, 162721, 161949, 95384, 94612, 93583, 9546495, 9349375, 9152255, 8954879, 8757759, 8495103, 8297983, 8100607, 7903487, 7706367, 7311615, 6851583, 6456831, 5996799, 5602047, 5142015, 4747263, 4024831, 3892479, 3432447, 3038207, 2578175, 2183679, 1723903, 1329407, 869375, 475135, 15103, 14844, 14584, 80117, 79858, 79598, 79339, 144872, 144612, 144353, 144094, 144092, 143833, 143831, 143572, 143570, 143311, 143309, 143050, 142791, 142788, 142529, 142270, 76732, 76473, 76214, 76211, 75952, 75693, 75690, 75431, 75172, 9634, 9375, 9116, 9113, 8854, 14136063, 13872639, 13609215, 13346047, 13082623, 12753663, 12490239, 12227071, 11963647, 11700223, 11502591, 11370495, 11173119, 10975487, 10843391, 10645759, 10448383, 10316287, 10118655, 9986559, 9788671, 9656575, 9524223, 9326591, 9194239, 9062143, 8864255, 8732159, 8664831, 8531967, 8464895, 8397567, 8264703, 8197375, 8130303, 7997439, 7930111, 7799035, 7667959, 7602676, 7471600, 7340524, 7209448, 7144165, 6947043, 6882013, 6750936, 6554323, 6423246, 6226633, 6095299, 5898686, 5767609, 5570996, 5439919, 5177767, 4915614, 4653462, 4391310, 4128901, 3866749, 3604597, 3342444, 3080292]);
  function paletteRgb(profile, color) {
    if (isDynamicProfile(profile)) return DYNAMIC_GLOBAL512_RGB[color];
    return PALETTE_RGB[profile][color];
  }

  // ../meshmonitor-src/src/utils/mcoImage/v3/bitReader.ts
  function bitLength(value) {
    if (!Number.isInteger(value) || value < 0) {
      throw new McoImageV3InvalidPayloadError("Invalid non-negative integer");
    }
    if (value === 0) return 0;
    return 32 - Math.clz32(value);
  }
  function bitCount(value) {
    let current = value >>> 0;
    let count = 0;
    while (current !== 0) {
      count += current & 1;
      current >>>= 1;
    }
    return count;
  }
  var BitReader = class {
    constructor(bytes, byteIndex = 0) {
      __publicField(this, "bytes");
      __publicField(this, "byteIndex");
      __publicField(this, "bitOffset");
      this.bytes = bytes;
      this.byteIndex = byteIndex;
      this.bitOffset = 0;
    }
    readBits(bits) {
      if (!Number.isInteger(bits) || bits < 0 || bits > 32) {
        throw new McoImageV3InvalidPayloadError("Invalid bit length");
      }
      let result = 0;
      let shift = 0;
      let remaining = bits;
      while (remaining > 0) {
        if (this.byteIndex >= this.bytes.length) {
          throw new McoImageV3InvalidPayloadError("Unexpected end of bits");
        }
        const available = 8 - this.bitOffset;
        const take = Math.min(available, remaining);
        const mask = take === 32 ? 4294967295 : 2 ** take - 1;
        result += (this.bytes[this.byteIndex] >> this.bitOffset & mask) * 2 ** shift;
        this.bitOffset += take;
        if (this.bitOffset === 8) {
          this.byteIndex++;
          this.bitOffset = 0;
        }
        shift += take;
        remaining -= take;
      }
      return result;
    }
    readBitVarUint() {
      let result = 0;
      let factor = 1;
      for (let i = 0; i < 5; i++) {
        const byte = this.readBits(8);
        result += (byte & 127) * factor;
        if ((byte & 128) === 0) return result;
        factor *= 128;
      }
      throw new McoImageV3InvalidPayloadError("Varuint is too long");
    }
    readRangeCompactUint(maxValue) {
      if (!Number.isInteger(maxValue) || maxValue < 0) {
        throw new McoImageV3InvalidPayloadError("Invalid range compact uint limit");
      }
      const value = maxValue <= 7 ? this.readBits(bitLength(maxValue)) : this.readCompactUint();
      if (value > maxValue) {
        throw new McoImageV3InvalidPayloadError("Range compact uint exceeds limit");
      }
      return value;
    }
    readBoundedCompactUint(maxValue) {
      if (!Number.isInteger(maxValue) || maxValue < 0) {
        throw new McoImageV3InvalidPayloadError("Invalid bounded compact uint limit");
      }
      if (maxValue <= 7) return this.readBits(bitLength(maxValue));
      let value;
      if (this.readBits(1) === 0) {
        value = this.readBits(2);
      } else if (this.readBits(1) === 0) {
        value = this.readBits(4) + 4;
      } else if (this.readBits(1) === 0) {
        value = this.readBits(8) + 20;
      } else {
        if (maxValue < 276) {
          throw new McoImageV3InvalidPayloadError("Invalid bounded compact uint escape");
        }
        value = this.readBits(bitLength(maxValue - 276)) + 276;
      }
      if (value > maxValue) {
        throw new McoImageV3InvalidPayloadError("Bounded compact uint exceeds limit");
      }
      return value;
    }
    readCompactUint() {
      if (this.readBits(1) === 0) return this.readBits(2);
      if (this.readBits(1) === 0) return this.readBits(4) + 4;
      if (this.readBits(1) === 0) return this.readBits(8) + 20;
      return this.readBitVarUint();
    }
    finish() {
      if (this.bitOffset !== 0) {
        const unusedMask = 255 << this.bitOffset & 255;
        if ((this.bytes[this.byteIndex] & unusedMask) !== 0) {
          throw new McoImageV3InvalidPayloadError("Non-zero padding bits");
        }
        this.byteIndex++;
        this.bitOffset = 0;
      }
      if (this.byteIndex !== this.bytes.length) {
        throw new McoImageV3InvalidPayloadError("Trailing payload bytes");
      }
    }
  };

  // ../meshmonitor-src/src/utils/mcoImage/v3/validate.ts
  function localBits(colorCount) {
    if (colorCount <= 1) return 0;
    return bitLength(colorCount - 1);
  }
  function geometryBits(size) {
    if (size <= 1) return 0;
    return bitLength(size - 1);
  }
  function validateDimensions(width, height) {
    if (!Number.isInteger(width) || !Number.isInteger(height) || width < MIN_SIZE || height < MIN_SIZE || width > MAX_SIZE || height > MAX_SIZE) {
      throw new McoImageV3InvalidPayloadError(
        `Image size must be ${MIN_SIZE}..${MAX_SIZE} in both axes`
      );
    }
  }
  function algorithmFromId(value) {
    if (!Number.isInteger(value) || value < 0 || value >= McoImageV3BlockAlgorithmName.length) {
      throw new McoImageV3InvalidPayloadError(`Unknown MCOimg v3 algorithm ${value}`);
    }
    return value;
  }
  function containerFromId(value) {
    if (!Number.isInteger(value) || value < 0 || value >= McoImageV3ContainerName.length) {
      throw new McoImageV3InvalidPayloadError(`Unknown MCOimg v3 container ${value}`);
    }
    return value;
  }
  function scanFromId(value) {
    if (!Number.isInteger(value) || value < 0 || value >= ScanModeName.length) {
      throw new McoImageV3InvalidPayloadError(`Unknown MCOimg v3 scan ${value}`);
    }
    return value;
  }
  function scanFromHeader(header) {
    return scanFromId((header & SCAN_MASK) >> SCAN_SHIFT);
  }
  function topLevelAlgorithm(container, context) {
    switch (container) {
      case McoImageV3Container.block:
      case McoImageV3Container.compactBlock:
      case McoImageV3Container.boundsBlock:
      case McoImageV3Container.compactBoundsBlock:
        return algorithmFromId(context);
      default:
        return McoImageV3BlockAlgorithm.rawGlobal;
    }
  }
  function canUseCompactBlockHeader(algorithm) {
    return algorithm === McoImageV3BlockAlgorithm.rawGlobal || algorithm === McoImageV3BlockAlgorithm.rawLocal || algorithm === McoImageV3BlockAlgorithm.biColorMask;
  }
  function blockAlgorithmUsesBackgroundRef(algorithm) {
    return algorithm === McoImageV3BlockAlgorithm.compactSparse || algorithm === McoImageV3BlockAlgorithm.varUintSparse || algorithm === McoImageV3BlockAlgorithm.biColorMask;
  }
  function validateTopLevelScan(container, algorithm, scan) {
    let requiresHorizontal = false;
    switch (container) {
      case McoImageV3Container.compactBlock:
      case McoImageV3Container.regions:
      case McoImageV3Container.compactRegionsStream:
      case McoImageV3Container.solidBackground:
      case McoImageV3Container.solidRects:
        requiresHorizontal = true;
        break;
      case McoImageV3Container.compactBoundsBlock:
        requiresHorizontal = canUseCompactBlockHeader(algorithm);
        break;
    }
    if (requiresHorizontal && scan !== ScanMode.h) {
      throw new McoImageV3InvalidPayloadError(
        `${McoImageV3ContainerName[container]} requires horizontal top-level scan`
      );
    }
    if (algorithm === McoImageV3BlockAlgorithm.quadtree && scan !== ScanMode.h) {
      throw new McoImageV3InvalidPayloadError("Quadtree requires horizontal scan");
    }
  }
  function validateImplicitWhiteBackground(container, algorithm, implicitWhiteBackground) {
    if (!implicitWhiteBackground) return;
    let allowed;
    if (container === McoImageV3Container.block || container === McoImageV3Container.compactBlock) {
      allowed = blockAlgorithmUsesBackgroundRef(algorithm);
    } else {
      allowed = true;
    }
    if (!allowed) {
      throw new McoImageV3InvalidPayloadError(
        "Implicit white background is not valid for this container"
      );
    }
  }

  // ../meshmonitor-src/src/utils/mcoImage/base91.ts
  var BASE91_ALPHABET = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789!#$%&()*+,./:;<=>?@[]^_`{|}~"';
  var BASE91_DECODE = new Map(
    Array.from(BASE91_ALPHABET).map((character, index) => [character.charCodeAt(0), index])
  );
  function base91Decode(text) {
    const output = [];
    let value = -1;
    let queue = 0;
    let bitCount2 = 0;
    for (let i = 0; i < text.length; i++) {
      const decoded = BASE91_DECODE.get(text.charCodeAt(i));
      if (decoded === void 0) {
        throw new McoImageV3InvalidPayloadError("Invalid basE91 character");
      }
      if (value < 0) {
        value = decoded;
      } else {
        value += decoded * 91;
        queue |= value << bitCount2;
        bitCount2 += (value & 8191) > 88 ? 13 : 14;
        while (bitCount2 > 7) {
          output.push(queue & 255);
          queue >>>= 8;
          bitCount2 -= 8;
        }
        value = -1;
      }
    }
    if (value >= 0) output.push((queue | value << bitCount2) & 255);
    return Uint8Array.from(output);
  }

  // ../meshmonitor-src/src/utils/mcoImage/v3/readers.ts
  function readDimensions(reader) {
    const mode = reader.readBits(2);
    let width;
    let height;
    switch (mode) {
      case DIMENSION_MODE_SQUARE64:
        width = reader.readBits(6) + 1;
        height = width;
        break;
      case DIMENSION_MODE_SMALL32:
        width = reader.readBits(5) + 1;
        height = reader.readBits(5) + 1;
        if (width === height) {
          throw new McoImageV3InvalidPayloadError("Non-canonical small square dimensions");
        }
        break;
      case DIMENSION_MODE_MEDIUM64:
        width = reader.readBits(6) + 1;
        height = reader.readBits(6) + 1;
        if (width === height || width <= 32 && height <= 32) {
          throw new McoImageV3InvalidPayloadError("Non-canonical medium dimensions");
        }
        break;
      case DIMENSION_MODE_EXTENDED: {
        const generalRectangle = reader.readBits(1) !== 0;
        if (!generalRectangle) {
          width = reader.readBits(8) + 1;
          height = width;
          if (width <= 64) {
            throw new McoImageV3InvalidPayloadError("Non-canonical extended square dimensions");
          }
        } else {
          width = reader.readBits(8) + 1;
          height = reader.readBits(8) + 1;
          if (width === height || width <= 64 && height <= 64) {
            throw new McoImageV3InvalidPayloadError("Non-canonical extended dimensions");
          }
        }
        break;
      }
      default:
        throw new McoImageV3InvalidPayloadError("Unknown dimension mode");
    }
    validateDimensions(width, height);
    return { width, height };
  }
  function readColorRef(reader, profile) {
    return colorFromProfileRef(profile, reader.readBits(globalBits(profile)));
  }
  function readBackgroundRef(reader, profile, implicitWhiteBackground) {
    return implicitWhiteBackground ? whiteIndexFor(profile) : readColorRef(reader, profile);
  }
  function readContextualColorRef(reader, profile, context) {
    const totalBits = globalBits(profile);
    const lowBits = Math.min(totalBits, 5);
    const lowMask = 2 ** lowBits - 1;
    if ((context & ~lowMask) !== 0) {
      throw new McoImageV3InvalidPayloadError("Solid background color context is out of range");
    }
    const remainingBits = totalBits - lowBits;
    const colorRef = remainingBits > 0 ? context | reader.readBits(remainingBits) << lowBits : context;
    return colorFromProfileRef(profile, colorRef);
  }
  function readSolidBackgroundColor(reader, profile, context, implicitWhiteBackground) {
    if (implicitWhiteBackground) {
      if (context !== 0) {
        throw new McoImageV3InvalidPayloadError(
          "Implicit white solid background must use zero context"
        );
      }
      return whiteIndexFor(profile);
    }
    return readContextualColorRef(reader, profile, context);
  }

  // ../meshmonitor-src/src/utils/mcoImage/v3/localPalette.ts
  function readLocalPalettePrefix(reader, profile) {
    const size = paletteSize(profile);
    if (size <= LOCAL_PALETTE_SMALL_LENGTH_LIMIT) {
      if (reader.readBits(1) !== 0) {
        return { descriptor: reader.readBits(LOCAL_PALETTE_DESCRIPTOR_BITS) };
      }
      return { length: reader.readBits(globalBits(profile)) + 1 };
    }
    if (reader.readBits(1) === 0) return { length: reader.readBits(6) + 1 };
    if (reader.readBits(1) === 0) return { length: reader.readBits(6) + 65 };
    if (reader.readBits(1) === 0) {
      const length = reader.readBits(8) + 129;
      if (length > size) throw new McoImageV3InvalidPayloadError("Invalid local palette size");
      return { length };
    }
    if (reader.readBits(1) === 0) {
      const length = reader.readBits(7) + 385;
      if (length > size) throw new McoImageV3InvalidPayloadError("Invalid local palette size");
      return { length };
    }
    return { descriptor: reader.readBits(LOCAL_PALETTE_DESCRIPTOR_BITS) };
  }
  function readLocalPaletteLength(reader, profile) {
    const size = paletteSize(profile);
    if (size <= LOCAL_PALETTE_SMALL_LENGTH_LIMIT) {
      return reader.readBits(globalBits(profile)) + 1;
    }
    if (reader.readBits(1) === 0) return reader.readBits(6) + 1;
    if (reader.readBits(1) === 0) return reader.readBits(6) + 65;
    if (size <= LOCAL_PALETTE_MEDIUM_LENGTH_LIMIT) {
      throw new McoImageV3InvalidPayloadError("Invalid local palette length prefix");
    }
    const length = reader.readBits(bitLength(size - 129)) + 129;
    if (length > size) throw new McoImageV3InvalidPayloadError("Invalid local palette size");
    return length;
  }
  function readLocalPaletteBitmapDescriptor(reader, profile) {
    const refs = [];
    for (let ref = 0; ref < paletteSize(profile); ref++) {
      if (reader.readBits(1) !== 0) refs.push(ref);
    }
    return refs;
  }
  function readLocalPaletteSortedDeltaDescriptor(reader, profile) {
    const count = readLocalPaletteLength(reader, profile);
    if (count <= 0 || count > paletteSize(profile)) {
      throw new McoImageV3InvalidPayloadError("Invalid sorted local palette size");
    }
    const refs = [reader.readBits(globalBits(profile))];
    while (refs.length < count) refs.push(refs[refs.length - 1] + reader.readCompactUint() + 1);
    return refs;
  }
  function readLocalPaletteRangeRunsDescriptor(reader, profile) {
    const runCount = reader.readRangeCompactUint(paletteSize(profile) - 1) + 1;
    if (runCount <= 0 || runCount > paletteSize(profile)) {
      throw new McoImageV3InvalidPayloadError("Invalid local palette range count");
    }
    const refs = [];
    let previousEnd = -1;
    for (let i = 0; i < runCount; i++) {
      const start = reader.readBits(globalBits(profile));
      const length = reader.readCompactUint() + 1;
      const end = start + length - 1;
      if (start <= previousEnd || end >= paletteSize(profile) || refs.length + length > paletteSize(profile)) {
        throw new McoImageV3InvalidPayloadError("Invalid local palette range");
      }
      for (let offset = 0; offset < length; offset++) refs.push(start + offset);
      previousEnd = end;
    }
    return refs;
  }
  function readLocalPaletteBankBitmapsDescriptor(reader, profile) {
    if (profile !== PaletteProfile.dynamicGlobal512) {
      throw new McoImageV3InvalidPayloadError("Bank bitmap descriptor requires dynamicGlobal512");
    }
    const bankMask = reader.readBits(8);
    if (bankMask === 0) throw new McoImageV3InvalidPayloadError("Empty bank bitmap palette");
    const refs = [];
    for (let bank = 0; bank < 8; bank++) {
      if ((bankMask & 1 << bank) === 0) continue;
      const beforeBank = refs.length;
      for (let offset = 0; offset < 64; offset++) {
        if (reader.readBits(1) !== 0) refs.push(bank << 6 | offset);
      }
      if (refs.length === beforeBank) {
        throw new McoImageV3InvalidPayloadError("Bank bitmap palette contains an empty bank");
      }
    }
    return refs;
  }
  function readLocalPaletteOrderedBanked8x64Descriptor(reader, profile) {
    if (profile !== PaletteProfile.dynamicGlobal512) {
      throw new McoImageV3InvalidPayloadError("Ordered banked descriptor requires dynamicGlobal512");
    }
    const count = readLocalPaletteLength(reader, profile);
    const multipleBanks = reader.readBits(1) !== 0;
    if (!multipleBanks) {
      if (count > 64) {
        throw new McoImageV3InvalidPayloadError("Single-bank palette contains too many colors");
      }
      const bank = reader.readBits(3);
      const refs2 = [];
      for (let i = 0; i < count; i++) refs2.push(bank << 6 | reader.readBits(6));
      return refs2;
    }
    const bankMask = reader.readBits(8);
    const bankTotal = bitCount(bankMask);
    if (bankTotal <= 1) {
      throw new McoImageV3InvalidPayloadError("Invalid ordered banked palette mask");
    }
    if (count > bankTotal * 64) {
      throw new McoImageV3InvalidPayloadError("Ordered banked palette contains too many colors");
    }
    const banks = [];
    for (let bank = 0; bank < 8; bank++) if ((bankMask & 1 << bank) !== 0) banks.push(bank);
    const bankBits = bitLength(bankTotal - 1);
    const refs = [];
    const used = /* @__PURE__ */ new Set();
    for (let i = 0; i < count; i++) {
      const bankIndex = reader.readBits(bankBits);
      if (bankIndex >= banks.length) {
        throw new McoImageV3InvalidPayloadError("Invalid ordered banked palette bank index");
      }
      used.add(bankIndex);
      refs.push(banks[bankIndex] << 6 | reader.readBits(6));
    }
    if (used.size !== bankTotal) {
      throw new McoImageV3InvalidPayloadError("Ordered banked palette contains an unused bank");
    }
    return refs;
  }
  function readLocalPaletteBankDescriptor(reader, profile) {
    if (profile !== PaletteProfile.dynamicGlobal512) {
      throw new McoImageV3InvalidPayloadError("Bank palette descriptor requires dynamicGlobal512");
    }
    const subtype = reader.readBits(1);
    if (subtype === LOCAL_PALETTE_BANK_DESCRIPTOR_BITMAPS) {
      return readLocalPaletteBankBitmapsDescriptor(reader, profile);
    }
    if (subtype === LOCAL_PALETTE_BANK_DESCRIPTOR_ORDERED_8X64) {
      return readLocalPaletteOrderedBanked8x64Descriptor(reader, profile);
    }
    throw new McoImageV3InvalidPayloadError("Unknown bank palette descriptor");
  }
  function readLocalPaletteDescriptorBody(reader, profile, descriptor) {
    let refs;
    switch (descriptor) {
      case LOCAL_PALETTE_DESCRIPTOR_BITMAP:
        refs = readLocalPaletteBitmapDescriptor(reader, profile);
        break;
      case LOCAL_PALETTE_DESCRIPTOR_SORTED_DELTA:
        refs = readLocalPaletteSortedDeltaDescriptor(reader, profile);
        break;
      case LOCAL_PALETTE_DESCRIPTOR_RANGE_RUNS:
        refs = readLocalPaletteRangeRunsDescriptor(reader, profile);
        break;
      case LOCAL_PALETTE_DESCRIPTOR_BANK_BITMAPS:
        refs = readLocalPaletteBankDescriptor(reader, profile);
        break;
      default:
        throw new McoImageV3InvalidPayloadError("Unknown local palette descriptor");
    }
    if (refs.length === 0 || refs.length > paletteSize(profile)) {
      throw new McoImageV3InvalidPayloadError("Invalid compact local palette size");
    }
    const colors = [];
    const seen = /* @__PURE__ */ new Set();
    for (const ref of refs) {
      if (!Number.isInteger(ref) || ref < 0 || ref >= paletteSize(profile) || seen.has(ref)) {
        throw new McoImageV3InvalidPayloadError("Invalid compact local palette");
      }
      seen.add(ref);
      colors.push(globalIndexForProfileRef(profile, ref));
    }
    return colors;
  }
  function readLocalPalette(reader, profile) {
    const prefix = readLocalPalettePrefix(reader, profile);
    if (prefix.descriptor !== void 0) {
      return readLocalPaletteDescriptorBody(reader, profile, prefix.descriptor);
    }
    const colors = [];
    const seen = /* @__PURE__ */ new Set();
    for (let i = 0; i < prefix.length; i++) {
      const color = readColorRef(reader, profile);
      if (seen.has(color)) throw new McoImageV3InvalidPayloadError("Duplicate local color");
      seen.add(color);
      colors.push(color);
    }
    return colors;
  }

  // ../meshmonitor-src/src/utils/mcoImage/v3/blockBodies.ts
  function readRegionGeometry(reader, imageWidth, imageHeight, compactGeometry) {
    const xBits = compactGeometry ? geometryBits(imageWidth) : 8;
    const yBits = compactGeometry ? geometryBits(imageHeight) : 8;
    const x = reader.readBits(xBits);
    const y = reader.readBits(yBits);
    if (x >= imageWidth || y >= imageHeight) {
      throw new McoImageV3InvalidPayloadError("Invalid v3 region origin");
    }
    const widthBits = compactGeometry ? geometryBits(imageWidth - x) : xBits;
    const heightBits = compactGeometry ? geometryBits(imageHeight - y) : yBits;
    const width = reader.readBits(widthBits) + 1;
    const height = reader.readBits(heightBits) + 1;
    if (x + width > imageWidth || y + height > imageHeight) {
      throw new McoImageV3InvalidPayloadError("Invalid v3 region");
    }
    return { x, y, width, height };
  }
  function readSignedCompactInt(reader) {
    const encoded = reader.readCompactUint();
    return (encoded & 1) === 0 ? Math.floor(encoded / 2) : -Math.floor((encoded + 1) / 2);
  }
  function readDeltaRegionGeometry(reader, previous, imageWidth, imageHeight) {
    const bounds = {
      x: previous.x + readSignedCompactInt(reader),
      y: previous.y + readSignedCompactInt(reader),
      width: previous.width + readSignedCompactInt(reader),
      height: previous.height + readSignedCompactInt(reader)
    };
    if (bounds.x < 0 || bounds.y < 0 || bounds.width <= 0 || bounds.height <= 0 || bounds.x + bounds.width > imageWidth || bounds.y + bounds.height > imageHeight) {
      throw new McoImageV3InvalidPayloadError("Invalid v3 delta region");
    }
    return bounds;
  }
  function rowLengthForScan(scan, width, height) {
    return scan === ScanMode.h || scan === ScanMode.s ? width : height;
  }
  function fromScanOrder(linear, width, height, scan) {
    if (linear.length !== width * height) {
      throw new McoImageV3InvalidPayloadError("Decoded pixel count does not match dimensions");
    }
    if (scan === ScanMode.h) return Array.from(linear);
    const result = new Array(width * height).fill(0);
    let index = 0;
    if (scan === ScanMode.v) {
      for (let x = 0; x < width; x++) for (let y = 0; y < height; y++) result[y * width + x] = linear[index++];
    } else if (scan === ScanMode.s) {
      for (let y = 0; y < height; y++) {
        if ((y & 1) === 0) {
          for (let x = 0; x < width; x++) result[y * width + x] = linear[index++];
        } else {
          for (let x = width - 1; x >= 0; x--) result[y * width + x] = linear[index++];
        }
      }
    } else if (scan === ScanMode.sv) {
      for (let x = 0; x < width; x++) {
        if ((x & 1) === 0) {
          for (let y = 0; y < height; y++) result[y * width + x] = linear[index++];
        } else {
          for (let y = height - 1; y >= 0; y--) result[y * width + x] = linear[index++];
        }
      }
    } else {
      throw new McoImageV3InvalidPayloadError(`Unknown scan mode ${scan}`);
    }
    return result;
  }
  function readQuadtreeNode(reader, pixels, stride, x, y, width, height, palette, bits) {
    const isSolid = reader.readBits(1) !== 0;
    if (isSolid) {
      const colorIndex = reader.readBits(bits);
      if (colorIndex >= palette.length) {
        throw new McoImageV3InvalidPayloadError("Quadtree color index out of range");
      }
      for (let dy = 0; dy < height; dy++) {
        const rowStart = (y + dy) * stride + x;
        for (let dx = 0; dx < width; dx++) pixels[rowStart + dx] = palette[colorIndex];
      }
      return;
    }
    if (width === 1 && height === 1) {
      throw new McoImageV3InvalidPayloadError("Quadtree splits a single pixel");
    }
    if (width === 1) {
      const topHeight2 = Math.floor(height / 2);
      readQuadtreeNode(reader, pixels, stride, x, y, width, topHeight2, palette, bits);
      readQuadtreeNode(reader, pixels, stride, x, y + topHeight2, width, height - topHeight2, palette, bits);
      return;
    }
    if (height === 1) {
      const leftWidth2 = Math.floor(width / 2);
      readQuadtreeNode(reader, pixels, stride, x, y, leftWidth2, height, palette, bits);
      readQuadtreeNode(reader, pixels, stride, x + leftWidth2, y, width - leftWidth2, height, palette, bits);
      return;
    }
    const leftWidth = Math.floor(width / 2);
    const topHeight = Math.floor(height / 2);
    readQuadtreeNode(reader, pixels, stride, x, y, leftWidth, topHeight, palette, bits);
    readQuadtreeNode(reader, pixels, stride, x + leftWidth, y, width - leftWidth, topHeight, palette, bits);
    readQuadtreeNode(reader, pixels, stride, x, y + topHeight, leftWidth, height - topHeight, palette, bits);
    readQuadtreeNode(reader, pixels, stride, x + leftWidth, y + topHeight, width - leftWidth, height - topHeight, palette, bits);
  }
  function readShortBitplaneRunLength(reader, remainingLength) {
    if (remainingLength <= 0) {
      throw new McoImageV3InvalidPayloadError("Invalid remaining bitplane run length");
    }
    if (reader.readBits(1) === 0) return 1;
    if (remainingLength < 2) throw new McoImageV3InvalidPayloadError("Bitplane run exceeds remaining pixels");
    if (reader.readBits(1) === 0) return 2;
    if (remainingLength < 3) throw new McoImageV3InvalidPayloadError("Bitplane run exceeds remaining pixels");
    if (reader.readBits(1) === 0) return 3;
    if (remainingLength < 4) throw new McoImageV3InvalidPayloadError("Bitplane run exceeds remaining pixels");
    return reader.readRangeCompactUint(remainingLength - 4) + 4;
  }
  function readAdaptiveBitplaneRuns(reader, pixels, bit, pixelCount, shortLengths) {
    let value = reader.readBits(1);
    let position = 0;
    while (position < pixelCount) {
      const length = shortLengths ? readShortBitplaneRunLength(reader, pixelCount - position) : reader.readRangeCompactUint(pixelCount - position - 1) + 1;
      if (length <= 0 || position + length > pixelCount) {
        throw new McoImageV3InvalidPayloadError("Adaptive bitplane RLE exceeds pixel count");
      }
      if (value !== 0) for (let i = 0; i < length; i++) pixels[position + i] |= 1 << bit;
      position += length;
      value ^= 1;
    }
  }
  function readSparseBitplane(reader, pixels, bit, pixelCount, minorityBit) {
    const count = reader.readRangeCompactUint(pixelCount - 1) + 1;
    if (count > pixelCount) {
      throw new McoImageV3InvalidPayloadError("Sparse bitplane count exceeds pixel count");
    }
    let previous = -1;
    for (let i = 0; i < count; i++) {
      const remainingPositions = count - i - 1;
      const maxGap = pixelCount - previous - remainingPositions - 2;
      const gap = reader.readRangeCompactUint(maxGap);
      const position = previous + gap + 1;
      if (position <= previous || position >= pixelCount) {
        throw new McoImageV3InvalidPayloadError("Sparse bitplane position out of range");
      }
      if (minorityBit === 0) pixels[position] &= ~(1 << bit);
      else pixels[position] |= 1 << bit;
      previous = position;
    }
  }
  function decodeAdaptiveBitplanesBody(reader, pixelCount, palette) {
    const bits = localBits(palette.length);
    const localPixels = new Array(pixelCount).fill(0);
    for (let bit = 0; bit < bits; bit++) {
      const first = reader.readBits(1);
      if (first === 0) {
        for (let i = 0; i < pixelCount; i++) localPixels[i] |= reader.readBits(1) << bit;
        continue;
      }
      const second = reader.readBits(1);
      if (second === 0) {
        readAdaptiveBitplaneRuns(reader, localPixels, bit, pixelCount, false);
        continue;
      }
      const third = reader.readBits(1);
      if (third === 0) {
        readAdaptiveBitplaneRuns(reader, localPixels, bit, pixelCount, true);
        continue;
      }
      switch (reader.readBits(2)) {
        case 0:
          break;
        case 1:
          for (let i = 0; i < pixelCount; i++) localPixels[i] |= 1 << bit;
          break;
        case 2:
          readSparseBitplane(reader, localPixels, bit, pixelCount, 1);
          break;
        case 3:
          for (let i = 0; i < pixelCount; i++) localPixels[i] |= 1 << bit;
          readSparseBitplane(reader, localPixels, bit, pixelCount, 0);
          break;
      }
    }
    return localPixels.map((index) => {
      if (index >= palette.length) {
        throw new McoImageV3InvalidPayloadError("Adaptive bitplane color index out of range");
      }
      return palette[index];
    });
  }
  function readCompactRowDeltaPredictor(reader) {
    if (reader.readBits(1) === 0) return ROW_DELTA_PREDICTOR_SAME;
    return reader.readBits(1) === 0 ? ROW_DELTA_PREDICTOR_LEFT : ROW_DELTA_PREDICTOR_RIGHT;
  }
  function compactRowDeltaPredictedValue(values, rowLength, row, x, predictor, useVirtualBaseRow) {
    if (row === 0 && useVirtualBaseRow) return 0;
    const previousStart = (row - 1) * rowLength;
    switch (predictor) {
      case ROW_DELTA_PREDICTOR_LEFT:
        return values[previousStart + (x === 0 ? rowLength - 1 : x - 1)];
      case ROW_DELTA_PREDICTOR_RIGHT:
        return values[previousStart + (x + 1 === rowLength ? 0 : x + 1)];
      default:
        return values[previousStart + x];
    }
  }
  function copyCompactRowDeltaPredictedRow(values, rowStart, rowLength, row, predictor, useVirtualBaseRow) {
    for (let x = 0; x < rowLength; x++) {
      values[rowStart + x] = compactRowDeltaPredictedValue(
        values,
        rowLength,
        row,
        x,
        predictor,
        useVirtualBaseRow
      );
    }
  }
  function readRowDeltaValue(reader, valueBits, maxValue) {
    const value = reader.readBits(valueBits);
    if (value > maxValue) throw new McoImageV3InvalidPayloadError("Row-delta value out of range");
    return value;
  }
  function readRowDeltaPredictor(reader, row, useVirtualBaseRow, allowShiftPredictors) {
    if (!allowShiftPredictors) return ROW_DELTA_PREDICTOR_SAME;
    const predictor = readCompactRowDeltaPredictor(reader);
    if (row === 0 && useVirtualBaseRow && predictor !== ROW_DELTA_PREDICTOR_SAME) {
      throw new McoImageV3InvalidPayloadError("Shifted row-delta predictor cannot use virtual row");
    }
    return predictor;
  }
  function readRowDeltaMask(reader, result, rowStart, rowLength, valueBits, maxValue, sameScalar) {
    const positions = [];
    for (let x = 0; x < rowLength; x++) if (reader.readBits(1) !== 0) positions.push(x);
    if (positions.length === 0) throw new McoImageV3InvalidPayloadError("Empty row-delta mask");
    if (sameScalar) {
      const value = readRowDeltaValue(reader, valueBits, maxValue);
      for (const x of positions) result[rowStart + x] = value;
    } else {
      for (const x of positions) result[rowStart + x] = readRowDeltaValue(reader, valueBits, maxValue);
    }
  }
  function readRowDeltaSegments(reader, result, rowStart, rowLength, valueBits, maxValue) {
    const positionBits = bitLength(rowLength - 1);
    const segmentCount = reader.readBits(bitLength(rowLength - 1)) + 1;
    let previousEnd = -1;
    for (let i = 0; i < segmentCount; i++) {
      const start = reader.readBits(positionBits);
      const length = reader.readBits(positionBits) + 1;
      if (start <= previousEnd || start + length > rowLength) {
        throw new McoImageV3InvalidPayloadError("Invalid row-delta segment");
      }
      for (let x = start; x < start + length; x++) {
        result[rowStart + x] = readRowDeltaValue(reader, valueBits, maxValue);
      }
      previousEnd = start + length - 1;
    }
  }
  function readRowDeltaBody(reader, count, rowLength, valueBits, maxValue) {
    if (rowLength <= 0 || count % rowLength !== 0) {
      throw new McoImageV3InvalidPayloadError("Invalid row-delta geometry");
    }
    if (count === 0) return [];
    const useVirtualBaseRow = reader.readBits(1) !== 0;
    const allowShiftPredictors = reader.readBits(1) !== 0;
    const result = new Array(count).fill(0);
    if (!useVirtualBaseRow) {
      for (let x = 0; x < rowLength; x++) result[x] = readRowDeltaValue(reader, valueBits, maxValue);
    }
    const rowCount = count / rowLength;
    let row = useVirtualBaseRow ? 0 : 1;
    while (row < rowCount) {
      const rowStart = row * rowLength;
      const op = reader.readBits(ROW_DELTA_OP_BITS);
      if (op === ROW_DELTA_OP_RAW) {
        for (let x = 0; x < rowLength; x++) result[rowStart + x] = readRowDeltaValue(reader, valueBits, maxValue);
        row++;
        continue;
      }
      if (op === ROW_DELTA_OP_REPEAT) {
        copyCompactRowDeltaPredictedRow(result, rowStart, rowLength, row, ROW_DELTA_PREDICTOR_SAME, useVirtualBaseRow);
        row++;
        continue;
      }
      if (op === ROW_DELTA_OP_INDEXED) {
        const predictor2 = readRowDeltaPredictor(reader, row, useVirtualBaseRow, allowShiftPredictors);
        copyCompactRowDeltaPredictedRow(result, rowStart, rowLength, row, predictor2, useVirtualBaseRow);
        const changeCount = reader.readBits(bitLength(rowLength));
        if (changeCount > rowLength) {
          throw new McoImageV3InvalidPayloadError("Row-delta change count exceeds row length");
        }
        const positionBits = bitLength(rowLength - 1);
        let previousX = -1;
        for (let i = 0; i < changeCount; i++) {
          const x = reader.readBits(positionBits);
          if (x >= rowLength || x <= previousX) {
            throw new McoImageV3InvalidPayloadError("Invalid row-delta change position");
          }
          result[rowStart + x] = readRowDeltaValue(reader, valueBits, maxValue);
          previousX = x;
        }
        row++;
        continue;
      }
      if (op !== ROW_DELTA_OP_EXTENDED) {
        throw new McoImageV3InvalidPayloadError("Unknown row-delta row op");
      }
      const extendedOp = reader.readBits(ROW_DELTA_EXTENDED_BITS);
      if (extendedOp === ROW_DELTA_EXTENDED_REPEAT_RUN) {
        if (row + 2 > rowCount) throw new McoImageV3InvalidPayloadError("Invalid row-delta repeat run");
        const repeatCount = reader.readRangeCompactUint(rowCount - row - 2) + 2;
        for (let repeat = 0; repeat < repeatCount; repeat++) {
          const repeatRow = row + repeat;
          copyCompactRowDeltaPredictedRow(
            result,
            repeatRow * rowLength,
            rowLength,
            repeatRow,
            ROW_DELTA_PREDICTOR_SAME,
            useVirtualBaseRow
          );
        }
        row += repeatCount;
        continue;
      }
      const predictor = readRowDeltaPredictor(reader, row, useVirtualBaseRow, allowShiftPredictors);
      copyCompactRowDeltaPredictedRow(result, rowStart, rowLength, row, predictor, useVirtualBaseRow);
      switch (extendedOp) {
        case ROW_DELTA_EXTENDED_MASK:
          readRowDeltaMask(reader, result, rowStart, rowLength, valueBits, maxValue, false);
          break;
        case ROW_DELTA_EXTENDED_SEGMENTS:
          readRowDeltaSegments(reader, result, rowStart, rowLength, valueBits, maxValue);
          break;
        case ROW_DELTA_EXTENDED_SAME_SCALAR_MASK:
          readRowDeltaMask(reader, result, rowStart, rowLength, valueBits, maxValue, true);
          break;
        default:
          throw new McoImageV3InvalidPayloadError("Unknown row-delta extended op");
      }
      row++;
    }
    return result;
  }
  function grayscaleDeltaFromCode(code) {
    if (code <= 0) throw new McoImageV3InvalidPayloadError("Invalid grayscale delta");
    return (code & 1) !== 0 ? Math.floor((code + 1) / 2) : -Math.floor(code / 2);
  }
  function readCompactRowDeltaValue(reader, values, rowLength, row, x, valueBits, predictor, useVirtualBaseRow, useResidual, maxValue) {
    const value = useResidual ? compactRowDeltaPredictedValue(values, rowLength, row, x, predictor, useVirtualBaseRow) + grayscaleDeltaFromCode(reader.readCompactUint() + 1) : reader.readBits(valueBits);
    if (value < 0 || value > maxValue) {
      throw new McoImageV3InvalidPayloadError("Compact row-delta value out of range");
    }
    return value;
  }
  function readCompactChangePositions(reader, count, rowLength) {
    const positions = [];
    let previousX = -1;
    for (let i = 0; i < count; i++) {
      const remainingPositions = count - i - 1;
      const maxGap = rowLength - previousX - remainingPositions - 2;
      const x = previousX + 1 + reader.readRangeCompactUint(maxGap);
      if (x >= rowLength) {
        throw new McoImageV3InvalidPayloadError("Compact row-delta position out of range");
      }
      positions.push(x);
      previousX = x;
    }
    return positions;
  }
  function readCompactRowDeltaBody(reader, count, rowLength, valueBits, directGrayscale, maxValue) {
    if (rowLength <= 0 || count % rowLength !== 0) {
      throw new McoImageV3InvalidPayloadError("Invalid compact row-delta geometry");
    }
    const useVirtualBaseRow = reader.readBits(1) !== 0;
    const result = new Array(count).fill(0);
    if (!useVirtualBaseRow) {
      for (let x = 0; x < rowLength; x++) {
        const value = reader.readBits(valueBits);
        if (value > maxValue) {
          throw new McoImageV3InvalidPayloadError("Compact row-delta first row value out of range");
        }
        result[x] = value;
      }
    }
    const rowCount = count / rowLength;
    let row = useVirtualBaseRow ? 0 : 1;
    while (row < rowCount) {
      const rowStart = row * rowLength;
      const op = reader.readBits(COMPACT_ROW_DELTA_OP_BITS);
      if (op === COMPACT_ROW_DELTA_OP_REPEAT || op === COMPACT_ROW_DELTA_OP_REPEAT_RUN) {
        const repeatCount = op === COMPACT_ROW_DELTA_OP_REPEAT ? 1 : reader.readRangeCompactUint(rowCount - row - 2) + 2;
        if (row + repeatCount > rowCount) {
          throw new McoImageV3InvalidPayloadError("Compact row-delta repeat exceeds row count");
        }
        for (let repeat = 0; repeat < repeatCount; repeat++) {
          const repeatRow = row + repeat;
          copyCompactRowDeltaPredictedRow(
            result,
            repeatRow * rowLength,
            rowLength,
            repeatRow,
            ROW_DELTA_PREDICTOR_SAME,
            useVirtualBaseRow
          );
        }
        row += repeatCount;
        continue;
      }
      if (op === COMPACT_ROW_DELTA_OP_RAW) {
        for (let x = 0; x < rowLength; x++) {
          const value = reader.readBits(valueBits);
          if (value > maxValue) {
            throw new McoImageV3InvalidPayloadError("Compact row-delta raw value out of range");
          }
          result[rowStart + x] = value;
        }
        row++;
        continue;
      }
      const predictor = readCompactRowDeltaPredictor(reader);
      if (row === 0 && useVirtualBaseRow && predictor !== ROW_DELTA_PREDICTOR_SAME) {
        throw new McoImageV3InvalidPayloadError("Shifted compact predictor cannot use virtual row");
      }
      copyCompactRowDeltaPredictedRow(result, rowStart, rowLength, row, predictor, useVirtualBaseRow);
      if (op === COMPACT_ROW_DELTA_OP_PREDICTED) {
        row++;
        continue;
      }
      const useResidual = directGrayscale && reader.readBits(1) !== 0;
      if (op === COMPACT_ROW_DELTA_OP_INDEXED || op === COMPACT_ROW_DELTA_OP_SAME_SCALAR) {
        const changeCount = reader.readRangeCompactUint(rowLength - 1) + 1;
        if (changeCount > rowLength) {
          throw new McoImageV3InvalidPayloadError("Compact row-delta change count exceeds row length");
        }
        const positions = readCompactChangePositions(reader, changeCount, rowLength);
        if (op === COMPACT_ROW_DELTA_OP_SAME_SCALAR) {
          const value = readCompactRowDeltaValue(
            reader,
            result,
            rowLength,
            row,
            positions[0],
            valueBits,
            predictor,
            useVirtualBaseRow,
            useResidual,
            maxValue
          );
          for (const x of positions) result[rowStart + x] = value;
        } else {
          for (const x of positions) {
            result[rowStart + x] = readCompactRowDeltaValue(
              reader,
              result,
              rowLength,
              row,
              x,
              valueBits,
              predictor,
              useVirtualBaseRow,
              useResidual,
              maxValue
            );
          }
        }
        row++;
        continue;
      }
      if (op === COMPACT_ROW_DELTA_OP_SEGMENTS || op === COMPACT_ROW_DELTA_OP_TRIMMED_MASK) {
        const positions = [];
        if (op === COMPACT_ROW_DELTA_OP_SEGMENTS) {
          const segmentCount = reader.readRangeCompactUint(rowLength - 1) + 1;
          if (segmentCount > rowLength) {
            throw new McoImageV3InvalidPayloadError("Compact row-delta segment count exceeds row length");
          }
          let previousEnd = 0;
          for (let i = 0; i < segmentCount; i++) {
            const remainingSegments = segmentCount - i - 1;
            const maxGap = rowLength - previousEnd - remainingSegments - 1;
            const gap = reader.readRangeCompactUint(maxGap);
            const start = previousEnd + gap;
            const maxLength = rowLength - start - remainingSegments;
            const length = reader.readRangeCompactUint(maxLength - 1) + 1;
            if (start < previousEnd || start + length > rowLength) {
              throw new McoImageV3InvalidPayloadError("Invalid compact row-delta segment");
            }
            for (let x = start; x < start + length; x++) positions.push(x);
            previousEnd = start + length;
          }
        } else {
          const start = reader.readRangeCompactUint(rowLength - 1);
          const span = reader.readRangeCompactUint(rowLength - start - 1) + 1;
          if (start + span > rowLength) {
            throw new McoImageV3InvalidPayloadError("Invalid compact row-delta mask bounds");
          }
          for (let offset = 0; offset < span; offset++) if (reader.readBits(1) !== 0) positions.push(start + offset);
          if (positions.length === 0) {
            throw new McoImageV3InvalidPayloadError("Empty compact row-delta mask");
          }
        }
        for (const x of positions) {
          result[rowStart + x] = readCompactRowDeltaValue(
            reader,
            result,
            rowLength,
            row,
            x,
            valueBits,
            predictor,
            useVirtualBaseRow,
            useResidual,
            maxValue
          );
        }
        row++;
        continue;
      }
      throw new McoImageV3InvalidPayloadError("Unsupported compact row-delta op");
    }
    return result;
  }
  function readRowRepeat(reader, count, rowLength, bits) {
    if (rowLength <= 0 || count % rowLength !== 0) {
      throw new McoImageV3InvalidPayloadError("Invalid row-repeat geometry");
    }
    const result = new Array(count).fill(0);
    for (let x = 0; x < rowLength; x++) result[x] = reader.readBits(bits);
    const rows = count / rowLength;
    for (let row = 1; row < rows; row++) {
      const rowStart = row * rowLength;
      const previousStart = rowStart - rowLength;
      if (reader.readBits(1) !== 0) {
        for (let x = 0; x < rowLength; x++) result[rowStart + x] = result[previousStart + x];
      } else {
        for (let x = 0; x < rowLength; x++) result[rowStart + x] = reader.readBits(bits);
      }
    }
    return result;
  }
  function decodeBitplanesBody(reader, count, palette) {
    const bits = localBits(palette.length);
    const localPixels = new Array(count).fill(0);
    for (let bit = 0; bit < bits; bit++) {
      const isRle = reader.readBits(1) !== 0;
      if (!isRle) {
        for (let i = 0; i < count; i++) localPixels[i] |= reader.readBits(1) << bit;
        continue;
      }
      let value = reader.readBits(1);
      let position = 0;
      while (position < count) {
        const length = reader.readRangeCompactUint(count - position - 1) + 1;
        if (position + length > count) {
          throw new McoImageV3InvalidPayloadError("Bitplane RLE exceeds pixel count");
        }
        if (value !== 0) for (let i = 0; i < length; i++) localPixels[position + i] |= 1 << bit;
        position += length;
        value ^= 1;
      }
    }
    return localPixels.map((index) => {
      if (index >= palette.length) {
        throw new McoImageV3InvalidPayloadError("Bitplane color index out of range");
      }
      return palette[index];
    });
  }
  function mapLocalPixels(localPixels, palette, label = "Shared palette color index out of range") {
    return localPixels.map((index) => {
      if (index >= palette.length) throw new McoImageV3InvalidPayloadError(label);
      return palette[index];
    });
  }
  function decodeBlockBody(reader, width, height, profile, algorithm, scan, implicitWhiteBackground, inheritedBackgroundColor = null) {
    const count = width * height;
    switch (algorithm) {
      case McoImageV3BlockAlgorithm.rawGlobal: {
        const result = [];
        for (let i = 0; i < count; i++) result.push(readColorRef(reader, profile));
        return result;
      }
      case McoImageV3BlockAlgorithm.rawLocal: {
        const palette = readLocalPalette(reader, profile);
        const bits = localBits(palette.length);
        const result = [];
        for (let i = 0; i < count; i++) {
          const index = reader.readBits(bits);
          if (index >= palette.length) throw new McoImageV3InvalidPayloadError("Local color index out of range");
          result.push(palette[index]);
        }
        return result;
      }
      case McoImageV3BlockAlgorithm.varUintRle:
      case McoImageV3BlockAlgorithm.compactRle: {
        const palette = readLocalPalette(reader, profile);
        const bits = localBits(palette.length);
        const result = [];
        while (result.length < count) {
          const colorIndex = reader.readBits(bits);
          if (colorIndex >= palette.length) {
            throw new McoImageV3InvalidPayloadError(
              algorithm === McoImageV3BlockAlgorithm.varUintRle ? "Varuint RLE color index out of range" : "Compact RLE color index out of range"
            );
          }
          const length = algorithm === McoImageV3BlockAlgorithm.varUintRle ? reader.readBitVarUint() : reader.readBoundedCompactUint(count - result.length - 1) + 1;
          if (length <= 0 || result.length + length > count) {
            throw new McoImageV3InvalidPayloadError("Invalid RLE length");
          }
          for (let i = 0; i < length; i++) result.push(palette[colorIndex]);
        }
        return result;
      }
      case McoImageV3BlockAlgorithm.lzPixels: {
        const palette = readLocalPalette(reader, profile);
        const bits = localBits(palette.length);
        const result = [];
        while (result.length < count) {
          const isMatch = reader.readBits(1) !== 0;
          if (isMatch) {
            const remaining = count - result.length;
            if (result.length === 0 || remaining < MIN_LZ_MATCH_LENGTH) {
              throw new McoImageV3InvalidPayloadError("Invalid LZ pixel match");
            }
            const distance = reader.readRangeCompactUint(result.length - 1) + 1;
            const length = reader.readRangeCompactUint(remaining - MIN_LZ_MATCH_LENGTH) + MIN_LZ_MATCH_LENGTH;
            if (distance > result.length || result.length + length > count) {
              throw new McoImageV3InvalidPayloadError("Invalid LZ pixel match");
            }
            for (let i = 0; i < length; i++) result.push(result[result.length - distance]);
          } else {
            const length = reader.readRangeCompactUint(count - result.length - 1) + 1;
            if (result.length + length > count) {
              throw new McoImageV3InvalidPayloadError("Invalid LZ pixel literal length");
            }
            for (let i = 0; i < length; i++) {
              const colorIndex = reader.readBits(bits);
              if (colorIndex >= palette.length) {
                throw new McoImageV3InvalidPayloadError("LZ pixel color index out of range");
              }
              result.push(palette[colorIndex]);
            }
          }
        }
        return result;
      }
      case McoImageV3BlockAlgorithm.quadtree: {
        if (scan !== ScanMode.h) throw new McoImageV3InvalidPayloadError("Quadtree requires horizontal scan");
        const palette = readLocalPalette(reader, profile);
        const result = new Array(count).fill(palette[0]);
        readQuadtreeNode(reader, result, width, 0, 0, width, height, palette, localBits(palette.length));
        return result;
      }
      case McoImageV3BlockAlgorithm.bitplanes: {
        const palette = readLocalPalette(reader, profile);
        return decodeBitplanesBody(reader, count, palette);
      }
      case McoImageV3BlockAlgorithm.adaptiveBitplanes: {
        const palette = readLocalPalette(reader, profile);
        return decodeAdaptiveBitplanesBody(reader, count, palette);
      }
      case McoImageV3BlockAlgorithm.directBitplanes:
        if (isGrayscaleProfile(profile)) {
          return decodeAdaptiveBitplanesBody(reader, count, Array.from({ length: paletteSize(profile) }, (_, i) => i));
        }
        if (isDynamicProfile(profile)) {
          return decodeAdaptiveBitplanesBody(reader, count, dynamicProfilePalette(profile));
        }
        throw new McoImageV3InvalidPayloadError("Direct bitplanes require a grayscale or dynamic profile");
      case McoImageV3BlockAlgorithm.rowDelta: {
        const palette = readLocalPalette(reader, profile);
        const local = readRowDeltaBody(
          reader,
          count,
          rowLengthForScan(scan, width, height),
          localBits(palette.length),
          palette.length - 1
        );
        return mapLocalPixels(local, palette, "Row-delta color index out of range");
      }
      case McoImageV3BlockAlgorithm.compactRowDelta: {
        const palette = readLocalPalette(reader, profile);
        const local = readCompactRowDeltaBody(
          reader,
          count,
          rowLengthForScan(scan, width, height),
          localBits(palette.length),
          false,
          palette.length - 1
        );
        return mapLocalPixels(local, palette, "Compact row-delta color index out of range");
      }
      case McoImageV3BlockAlgorithm.directRowDelta:
        if (isGrayscaleProfile(profile)) {
          return readCompactRowDeltaBody(
            reader,
            count,
            rowLengthForScan(scan, width, height),
            globalBits(profile),
            true,
            paletteSize(profile) - 1
          );
        }
        if (isDynamicProfile(profile)) {
          const profilePixels = readCompactRowDeltaBody(
            reader,
            count,
            rowLengthForScan(scan, width, height),
            globalBits(profile),
            false,
            paletteSize(profile) - 1
          );
          const palette = dynamicProfilePalette(profile);
          return profilePixels.map((index) => palette[index]);
        }
        throw new McoImageV3InvalidPayloadError("Direct row-delta requires a grayscale or dynamic profile");
      case McoImageV3BlockAlgorithm.varUintSparse:
      case McoImageV3BlockAlgorithm.compactSparse: {
        const background = inheritedBackgroundColor == null ? readBackgroundRef(reader, profile, implicitWhiteBackground) : inheritedBackgroundColor;
        const palette = readLocalPalette(reader, profile);
        if (palette.includes(background)) {
          throw new McoImageV3InvalidPayloadError("Sparse palette contains background");
        }
        const bits = localBits(palette.length);
        const result = new Array(count).fill(background);
        const segmentCount = algorithm === McoImageV3BlockAlgorithm.varUintSparse ? reader.readBitVarUint() : reader.readBoundedCompactUint(count - 1) + 1;
        if (segmentCount <= 0 || segmentCount > count) {
          throw new McoImageV3InvalidPayloadError("Invalid sparse segment count");
        }
        let pos = 0;
        for (let i = 0; i < segmentCount; i++) {
          if (algorithm === McoImageV3BlockAlgorithm.varUintSparse) {
            const skip = reader.readBitVarUint();
            if (skip > count - pos) throw new McoImageV3InvalidPayloadError("Invalid varuint sparse skip");
            pos += skip;
            if (pos >= count) throw new McoImageV3InvalidPayloadError("Invalid varuint sparse segment start");
          } else {
            if (pos >= count) throw new McoImageV3InvalidPayloadError("Invalid compact sparse segment count");
            pos += reader.readBoundedCompactUint(count - pos - 1);
          }
          const colorIndex = reader.readBits(bits);
          if (colorIndex >= palette.length) {
            throw new McoImageV3InvalidPayloadError("Sparse color index out of range");
          }
          const length = algorithm === McoImageV3BlockAlgorithm.varUintSparse ? reader.readBitVarUint() : reader.readBoundedCompactUint(count - pos - 1) + 1;
          if (length <= 0 || pos + length > count) {
            throw new McoImageV3InvalidPayloadError("Invalid sparse segment length");
          }
          for (let j = 0; j < length; j++) result[pos + j] = palette[colorIndex];
          pos += length;
        }
        return result;
      }
      case McoImageV3BlockAlgorithm.biColorMask: {
        const background = inheritedBackgroundColor == null ? readBackgroundRef(reader, profile, implicitWhiteBackground) : inheritedBackgroundColor;
        const foreground = readColorRef(reader, profile);
        const result = [];
        for (let i = 0; i < count; i++) result.push(reader.readBits(1) !== 0 ? foreground : background);
        return result;
      }
      case McoImageV3BlockAlgorithm.rowRepeat: {
        const palette = readLocalPalette(reader, profile);
        const local = readRowRepeat(
          reader,
          count,
          rowLengthForScan(scan, width, height),
          localBits(palette.length)
        );
        return mapLocalPixels(local, palette, "Row-repeat color index out of range");
      }
      default:
        throw new McoImageV3InvalidPayloadError(`Unsupported MCOimg v3 algorithm ${algorithm}`);
    }
  }
  function decodeBlockBodyWithSharedPalette(reader, width, height, algorithm, scan, palette, backgroundColor) {
    const count = width * height;
    const bits = localBits(palette.length);
    switch (algorithm) {
      case McoImageV3BlockAlgorithm.rawLocal: {
        const local = [];
        for (let i = 0; i < count; i++) local.push(reader.readBits(bits));
        return mapLocalPixels(local, palette);
      }
      case McoImageV3BlockAlgorithm.varUintRle:
      case McoImageV3BlockAlgorithm.compactRle: {
        const result = [];
        while (result.length < count) {
          const colorIndex = reader.readBits(bits);
          if (colorIndex >= palette.length) {
            throw new McoImageV3InvalidPayloadError("Shared RLE palette index out of range");
          }
          const length = algorithm === McoImageV3BlockAlgorithm.varUintRle ? reader.readBitVarUint() : reader.readBoundedCompactUint(count - result.length - 1) + 1;
          if (length <= 0 || result.length + length > count) {
            throw new McoImageV3InvalidPayloadError("Invalid shared RLE length");
          }
          for (let i = 0; i < length; i++) result.push(palette[colorIndex]);
        }
        return result;
      }
      case McoImageV3BlockAlgorithm.varUintSparse:
      case McoImageV3BlockAlgorithm.compactSparse: {
        const segmentCount = algorithm === McoImageV3BlockAlgorithm.varUintSparse ? reader.readBitVarUint() : reader.readBoundedCompactUint(count - 1) + 1;
        if (segmentCount <= 0 || segmentCount > count) {
          throw new McoImageV3InvalidPayloadError("Invalid shared sparse segment count");
        }
        const result = new Array(count).fill(backgroundColor);
        let pos = 0;
        for (let i = 0; i < segmentCount; i++) {
          if (algorithm === McoImageV3BlockAlgorithm.varUintSparse) {
            const skip = reader.readBitVarUint();
            if (skip > count - pos) throw new McoImageV3InvalidPayloadError("Invalid shared varuint sparse skip");
            pos += skip;
            if (pos >= count) throw new McoImageV3InvalidPayloadError("Invalid shared varuint sparse segment start");
          } else {
            if (pos >= count) throw new McoImageV3InvalidPayloadError("Invalid shared compact sparse segment count");
            pos += reader.readBoundedCompactUint(count - pos - 1);
          }
          const colorIndex = reader.readBits(bits);
          if (colorIndex >= palette.length || palette[colorIndex] === backgroundColor) {
            throw new McoImageV3InvalidPayloadError("Invalid shared sparse color");
          }
          const length = algorithm === McoImageV3BlockAlgorithm.varUintSparse ? reader.readBitVarUint() : reader.readBoundedCompactUint(count - pos - 1) + 1;
          if (length <= 0 || pos + length > count) {
            throw new McoImageV3InvalidPayloadError("Invalid shared sparse segment length");
          }
          for (let j = 0; j < length; j++) result[pos + j] = palette[colorIndex];
          pos += length;
        }
        return result;
      }
      case McoImageV3BlockAlgorithm.lzPixels: {
        const result = [];
        while (result.length < count) {
          const isMatch = reader.readBits(1) !== 0;
          if (isMatch) {
            const remaining = count - result.length;
            if (result.length === 0 || remaining < MIN_LZ_MATCH_LENGTH) {
              throw new McoImageV3InvalidPayloadError("Invalid LZ pixel match");
            }
            const distance = reader.readRangeCompactUint(result.length - 1) + 1;
            const length = reader.readRangeCompactUint(remaining - MIN_LZ_MATCH_LENGTH) + MIN_LZ_MATCH_LENGTH;
            if (distance > result.length || result.length + length > count) {
              throw new McoImageV3InvalidPayloadError("Invalid LZ pixel match");
            }
            for (let i = 0; i < length; i++) result.push(result[result.length - distance]);
          } else {
            const length = reader.readRangeCompactUint(count - result.length - 1) + 1;
            for (let i = 0; i < length; i++) {
              const colorIndex = reader.readBits(bits);
              if (colorIndex >= palette.length) {
                throw new McoImageV3InvalidPayloadError("LZ shared palette index out of range");
              }
              result.push(palette[colorIndex]);
            }
          }
        }
        return result;
      }
      case McoImageV3BlockAlgorithm.quadtree: {
        if (scan !== ScanMode.h) throw new McoImageV3InvalidPayloadError("Quadtree requires horizontal scan");
        const result = new Array(count).fill(palette[0]);
        readQuadtreeNode(reader, result, width, 0, 0, width, height, palette, bits);
        return result;
      }
      case McoImageV3BlockAlgorithm.bitplanes:
        return decodeBitplanesBody(reader, count, palette);
      case McoImageV3BlockAlgorithm.adaptiveBitplanes:
        return decodeAdaptiveBitplanesBody(reader, count, palette);
      case McoImageV3BlockAlgorithm.rowDelta:
        return mapLocalPixels(
          readRowDeltaBody(reader, count, rowLengthForScan(scan, width, height), bits, palette.length - 1),
          palette
        );
      case McoImageV3BlockAlgorithm.compactRowDelta:
        return mapLocalPixels(
          readCompactRowDeltaBody(reader, count, rowLengthForScan(scan, width, height), bits, false, palette.length - 1),
          palette
        );
      case McoImageV3BlockAlgorithm.biColorMask: {
        const foregroundIndex = reader.readBits(bits);
        if (foregroundIndex >= palette.length) {
          throw new McoImageV3InvalidPayloadError("Invalid shared bi-color foreground");
        }
        const foreground = palette[foregroundIndex];
        if (foreground === backgroundColor) {
          throw new McoImageV3InvalidPayloadError("Shared bi-color foreground equals background");
        }
        const result = [];
        for (let i = 0; i < count; i++) result.push(reader.readBits(1) !== 0 ? foreground : backgroundColor);
        return result;
      }
      case McoImageV3BlockAlgorithm.rowRepeat:
        return mapLocalPixels(
          readRowRepeat(reader, count, rowLengthForScan(scan, width, height), bits),
          palette
        );
      default:
        throw new McoImageV3InvalidPayloadError(
          "MCOimg v3 algorithm cannot use a shared region palette"
        );
    }
  }

  // ../meshmonitor-src/src/utils/mcoImage/v3/decoder.ts
  function decodeBoundsBlockBody(reader, width, height, profile, algorithm, scan, compactGeometry, implicitWhiteBackground) {
    const background = readBackgroundRef(reader, profile, implicitWhiteBackground);
    const bounds = readRegionGeometry(reader, width, height, compactGeometry);
    const croppedLinear = decodeBlockBody(
      reader,
      bounds.width,
      bounds.height,
      profile,
      algorithm,
      scan,
      implicitWhiteBackground,
      background
    );
    const cropped = fromScanOrder(croppedLinear, bounds.width, bounds.height, scan);
    const pixels = new Array(width * height).fill(background);
    for (let row = 0; row < bounds.height; row++) {
      const srcStart = row * bounds.width;
      const dstStart = (bounds.y + row) * width + bounds.x;
      for (let col = 0; col < bounds.width; col++) pixels[dstStart + col] = cropped[srcStart + col];
    }
    return pixels;
  }
  function decodeRegionsBody(reader, width, height, profile, regionCountContext, compactGeometry, implicitWhiteBackground) {
    const background = readBackgroundRef(reader, profile, implicitWhiteBackground);
    const regionCount = regionCountContext + 1;
    if (regionCount > MAX_REGIONS) throw new McoImageV3InvalidPayloadError("Invalid v3 region count");
    const hasCommonBlockHeader = compactGeometry && reader.readBits(1) !== 0;
    const hasDeltaGeometry = compactGeometry && reader.readBits(1) !== 0;
    const hasSharedLocalPalette = compactGeometry && reader.readBits(1) !== 0;
    let hasHybridCommonHeader = false;
    let commonAlgorithm = null;
    let commonScan = null;
    if (hasCommonBlockHeader) {
      const commonAlgorithmId = reader.readBits(5);
      hasHybridCommonHeader = commonAlgorithmId === HYBRID_COMMON_REGION_ALGORITHM_MARKER;
      commonAlgorithm = algorithmFromId(hasHybridCommonHeader ? reader.readBits(5) : commonAlgorithmId);
      commonScan = canUseCompactBlockHeader(commonAlgorithm) ? ScanMode.h : scanFromId(reader.readBits(2));
    }
    const sharedLocalPalette = hasSharedLocalPalette ? readLocalPalette(reader, profile) : null;
    const pixels = new Array(width * height).fill(background);
    let previousBounds = null;
    for (let i = 0; i < regionCount; i++) {
      const bounds = hasDeltaGeometry && i > 0 && previousBounds !== null ? readDeltaRegionGeometry(reader, previousBounds, width, height) : readRegionGeometry(reader, width, height, compactGeometry);
      previousBounds = bounds;
      const hasIndividualHeader = hasHybridCommonHeader ? reader.readBits(1) !== 0 : !hasCommonBlockHeader;
      const algorithm = hasIndividualHeader ? algorithmFromId(reader.readBits(5)) : commonAlgorithm;
      if (algorithm === null) {
        throw new McoImageV3InvalidPayloadError("Missing common region header");
      }
      const scan = hasIndividualHeader ? canUseCompactBlockHeader(algorithm) ? ScanMode.h : scanFromId(reader.readBits(2)) : commonScan;
      if (scan === null) {
        throw new McoImageV3InvalidPayloadError("Missing common region header");
      }
      const linear = sharedLocalPalette == null ? decodeBlockBody(
        reader,
        bounds.width,
        bounds.height,
        profile,
        algorithm,
        scan,
        implicitWhiteBackground,
        background
      ) : decodeBlockBodyWithSharedPalette(
        reader,
        bounds.width,
        bounds.height,
        algorithm,
        scan,
        sharedLocalPalette,
        background
      );
      const regionPixels = fromScanOrder(linear, bounds.width, bounds.height, scan);
      for (let row = 0; row < bounds.height; row++) {
        const srcStart = row * bounds.width;
        const dstStart = (bounds.y + row) * width + bounds.x;
        for (let col = 0; col < bounds.width; col++) pixels[dstStart + col] = regionPixels[srcStart + col];
      }
    }
    return pixels;
  }
  function decodeSolidRectsBody(reader, width, height, profile, rectCountContext, implicitWhiteBackground) {
    const background = readBackgroundRef(reader, profile, implicitWhiteBackground);
    const palette = readLocalPalette(reader, profile);
    const bits = localBits(palette.length);
    const rectCount = rectCountContext + (reader.readBits(1) << 5) + 1;
    if (rectCount > 64) throw new McoImageV3InvalidPayloadError("Invalid solid rect count");
    const pixels = new Array(width * height).fill(background);
    for (let i = 0; i < rectCount; i++) {
      const bounds = readRegionGeometry(reader, width, height, true);
      const colorIndex = reader.readBits(bits);
      if (colorIndex >= palette.length) {
        throw new McoImageV3InvalidPayloadError("Solid rect color index out of range");
      }
      for (let row = 0; row < bounds.height; row++) {
        const start = (bounds.y + row) * width + bounds.x;
        for (let col = 0; col < bounds.width; col++) pixels[start + col] = palette[colorIndex];
      }
    }
    return pixels;
  }
  function parseBodyPreamble(bodyLike) {
    const body = bodyLike;
    if (body.length < 4) throw new McoImageV3InvalidPayloadError("MCOimg v3 payload too short");
    const packetNonce = body[0];
    const header = body[1];
    const scan = scanFromHeader(header);
    const hasTransparentColor = (header & TRANSPARENT_FLAG) !== 0;
    const implicitWhiteBackground = (header & IMPLICIT_WHITE_BACKGROUND_FLAG) !== 0;
    const profile = profileFromId(header & PROFILE_MASK);
    const reader = new BitReader(body, 2);
    const dimensions = readDimensions(reader);
    const containerByte = reader.readBits(8);
    const container = containerFromId(containerByte >> CONTAINER_CONTEXT_CONTAINER_SHIFT);
    const containerContext = containerByte & CONTAINER_CONTEXT_MASK;
    const algorithm = topLevelAlgorithm(container, containerContext);
    if (container === McoImageV3Container.block && canUseCompactBlockHeader(algorithm)) {
      throw new McoImageV3InvalidPayloadError("Scan-independent v3 block must use compactBlock");
    }
    if (container === McoImageV3Container.compactBlock && !canUseCompactBlockHeader(algorithm)) {
      throw new McoImageV3InvalidPayloadError("compactBlock cannot be used with scan-dependent algorithms");
    }
    validateTopLevelScan(container, algorithm, scan);
    validateImplicitWhiteBackground(container, algorithm, implicitWhiteBackground);
    return {
      body,
      packetNonce,
      header,
      scan,
      hasTransparentColor,
      implicitWhiteBackground,
      profile,
      reader,
      width: dimensions.width,
      height: dimensions.height,
      container,
      containerContext,
      algorithm
    };
  }
  function decodeV3Body(body) {
    const preamble = parseBodyPreamble(body);
    const {
      reader,
      width,
      height,
      profile,
      scan,
      container,
      containerContext,
      algorithm,
      hasTransparentColor,
      implicitWhiteBackground
    } = preamble;
    const transparentColor = hasTransparentColor ? readColorRef(reader, profile) : null;
    let pixels;
    switch (container) {
      case McoImageV3Container.block:
        pixels = fromScanOrder(
          decodeBlockBody(reader, width, height, profile, algorithm, scan, implicitWhiteBackground),
          width,
          height,
          scan
        );
        break;
      case McoImageV3Container.compactBlock:
        pixels = fromScanOrder(
          decodeBlockBody(reader, width, height, profile, algorithm, ScanMode.h, implicitWhiteBackground),
          width,
          height,
          ScanMode.h
        );
        break;
      case McoImageV3Container.boundsBlock:
        pixels = decodeBoundsBlockBody(
          reader,
          width,
          height,
          profile,
          algorithm,
          scan,
          false,
          implicitWhiteBackground
        );
        break;
      case McoImageV3Container.compactBoundsBlock:
        pixels = decodeBoundsBlockBody(
          reader,
          width,
          height,
          profile,
          algorithm,
          scan,
          true,
          implicitWhiteBackground
        );
        break;
      case McoImageV3Container.regions:
        pixels = decodeRegionsBody(
          reader,
          width,
          height,
          profile,
          containerContext,
          false,
          implicitWhiteBackground
        );
        break;
      case McoImageV3Container.compactRegionsStream:
        pixels = decodeRegionsBody(
          reader,
          width,
          height,
          profile,
          containerContext,
          true,
          implicitWhiteBackground
        );
        break;
      case McoImageV3Container.solidBackground:
        pixels = new Array(width * height).fill(
          readSolidBackgroundColor(reader, profile, containerContext, implicitWhiteBackground)
        );
        break;
      case McoImageV3Container.solidRects:
        pixels = decodeSolidRectsBody(
          reader,
          width,
          height,
          profile,
          containerContext,
          implicitWhiteBackground
        );
        break;
      default:
        throw new McoImageV3InvalidPayloadError("Unknown MCOimg v3 container");
    }
    reader.finish();
    return { width, height, paletteProfile: profile, pixels, transparentColor };
  }
  function decodeV3BodyWithoutNonce(bodyWithoutNonce) {
    const body = new Uint8Array(bodyWithoutNonce.length + 1);
    body.set(bodyWithoutNonce, 1);
    return decodeV3Body(body);
  }
  function decodeV3AppPayload(payload) {
    if (payload.length < 2 || payload[0] !== SUBTYPE_VERSION) {
      const actual = payload.length === 0 ? "empty" : `0x${payload[0].toString(16).padStart(2, "0")}`;
      throw new McoImageV3InvalidPayloadError(
        `Unsupported MCOimg app subtype/version ${actual}`
      );
    }
    return decodeV3Body(payload.subarray(1));
  }
  function decodeV3Text(text) {
    if (typeof text !== "string" || !text.startsWith(TEXT_PREFIX)) {
      throw new McoImageV3InvalidPayloadError("Missing im3: prefix");
    }
    return decodeV3AppPayload(base91Decode(text.slice(TEXT_PREFIX.length)));
  }

  // ../meshmonitor-src/src/utils/mcoImage/v3/rgba.ts
  function v3ToRgba(image) {
    const { width, height, paletteProfile, pixels, transparentColor } = image;
    const rgba = new Uint8ClampedArray(width * height * 4);
    for (let i = 0; i < width * height; i++) {
      const px = pixels[i];
      const rgb = paletteRgb(paletteProfile, px);
      if (rgb === void 0) throw new McoImageV3InvalidPayloadError(`No RGB entry for pixel value ${px}`);
      const o = i * 4;
      rgba[o] = rgb >> 16 & 255;
      rgba[o + 1] = rgb >> 8 & 255;
      rgba[o + 2] = rgb & 255;
      rgba[o + 3] = px === transparentColor ? 0 : 255;
    }
    return rgba;
  }

  // ../meshmonitor-src/src/utils/mcoImage/mcotxt/errors.ts
  var McotxtCodecError = class extends Error {
    constructor(code, message) {
      super(message);
      __publicField(this, "code");
      this.name = "McotxtCodecError";
      this.code = code;
      Object.setPrototypeOf(this, new.target.prototype);
    }
  };
  var MCOTXT_UNSUPPORTED_CODES = /* @__PURE__ */ new Set([
    "unknownVersion",
    "unsupportedModelGeneration",
    "modelUnavailable"
  ]);

  // ../meshmonitor-src/src/utils/mcoImage/v4/errors.ts
  var McoImageV4CodecError = class extends Error {
    constructor(message) {
      super(message);
      this.name = "McoImageV4CodecError";
      Object.setPrototypeOf(this, new.target.prototype);
    }
  };
  var McoImageV4InvalidPayloadError = class extends McoImageV4CodecError {
    constructor(message) {
      super(message);
      this.name = "McoImageV4InvalidPayloadError";
    }
  };
  var McoImageV4UnsupportedFormatError = class extends McoImageV4CodecError {
    constructor(message) {
      super(message);
      this.name = "McoImageV4UnsupportedFormatError";
    }
  };
  var McoImageV4TooLargeError = class extends McoImageV4CodecError {
    constructor(message) {
      super(message);
      this.name = "McoImageV4TooLargeError";
    }
  };

  // ../meshmonitor-src/src/utils/mcoImage/v4/bitReader.ts
  var V4BitReader = class {
    constructor(bytes, bitLimit) {
      __publicField(this, "bytes");
      __publicField(this, "bitLimit");
      __publicField(this, "bitIndex", 0);
      this.bytes = bytes;
      this.bitLimit = bitLimit != null ? bitLimit : bytes.length * 8;
    }
    get remainingBits() {
      return this.bitLimit - this.bitIndex;
    }
    get byteOffset() {
      return this.bitIndex + 7 >> 3;
    }
    readBit() {
      return this.readBits(1) !== 0;
    }
    readBits(bits) {
      if (bits < 0 || bits > 32 || this.bitIndex + bits > this.bitLimit) {
        throw new McoImageV4InvalidPayloadError("Unexpected end of v4 bits");
      }
      let value = 0;
      for (let shift = 0; shift < bits; shift++) {
        const byte = this.bytes[this.bitIndex >> 3];
        value += (byte >> (this.bitIndex & 7) & 1) * 2 ** shift;
        this.bitIndex++;
      }
      return value;
    }
    readCompactUint() {
      if (this.readBits(1) === 0) return this.readBits(2);
      if (this.readBits(1) === 0) return this.readBits(4) + 4;
      if (this.readBits(1) === 0) return this.readBits(8) + 20;
      const value = this.readCanonicalBitVarUint();
      if (value <= 275) {
        throw new McoImageV4InvalidPayloadError("Non-canonical v4 compact uint");
      }
      return value;
    }
    readCanonicalBitVarUint() {
      let result = 0;
      let shift = 0;
      for (let i = 0; i < 5; i++) {
        const byte = this.readBits(8);
        result += (byte & 127) * 2 ** shift;
        if ((byte & 128) === 0) {
          if (i > 0 && (byte & 127) === 0) {
            throw new McoImageV4InvalidPayloadError("Non-canonical v4 bit varuint");
          }
          return result;
        }
        shift += 7;
      }
      throw new McoImageV4InvalidPayloadError("V4 bit varuint is too long");
    }
    readBytes(length) {
      if (length < 0 || length > Math.floor(this.remainingBits / 8)) {
        throw new McoImageV4InvalidPayloadError("Unexpected end of v4 bits");
      }
      const out = new Uint8Array(length);
      for (let i = 0; i < length; i++) out[i] = this.readBits(8);
      return out;
    }
    finish() {
      while (this.bitIndex < this.bitLimit) {
        if (this.readBits(1) !== 0) {
          throw new McoImageV4InvalidPayloadError("Non-zero MCOimg v4 padding");
        }
      }
    }
    finishByte() {
      const padding = this.bitIndex & 7;
      if (padding === 0) return;
      const remaining = 8 - padding;
      if (this.readBits(remaining) !== 0) {
        throw new McoImageV4InvalidPayloadError("Non-zero MCOimg v4 padding");
      }
    }
  };
  var V4ByteReader = class {
    constructor(bytes) {
      __publicField(this, "bytes");
      __publicField(this, "offset", 0);
      this.bytes = bytes;
    }
    get remaining() {
      return this.bytes.length - this.offset;
    }
    readByte() {
      if (this.offset >= this.bytes.length) {
        throw new McoImageV4InvalidPayloadError("Unexpected end of v4 bytes");
      }
      return this.bytes[this.offset++];
    }
    readCanonicalVarUint7() {
      let result = 0;
      let shift = 0;
      for (let i = 0; i < 5; i++) {
        const byte = this.readByte();
        result += (byte & 127) * 2 ** shift;
        if ((byte & 128) === 0) {
          if (i > 0 && (byte & 127) === 0) {
            throw new McoImageV4InvalidPayloadError("Non-canonical v4 byte varuint");
          }
          return result;
        }
        shift += 7;
      }
      throw new McoImageV4InvalidPayloadError("V4 byte varuint is too long");
    }
    readBytes(length) {
      if (length < 0 || length > this.remaining) {
        throw new McoImageV4InvalidPayloadError("Unexpected end of v4 bytes");
      }
      const result = this.bytes.slice(this.offset, this.offset + length);
      this.offset += length;
      return result;
    }
    readUint32Le() {
      const b0 = this.readByte();
      const b1 = this.readByte();
      const b2 = this.readByte();
      const b3 = this.readByte();
      return (b0 | b1 << 8 | b2 << 16 | b3 << 24) >>> 0;
    }
  };

  // ../meshmonitor-src/src/utils/mcoImage/v4/budget.ts
  var V4DecodeBudget = class {
    constructor(limits) {
      this.limits = limits;
      __publicField(this, "figures", 0);
      __publicField(this, "points", 0);
      __publicField(this, "textCodePoints", 0);
      __publicField(this, "rasterLayers", 0);
      __publicField(this, "rasterPixels", 0);
      __publicField(this, "depth", 0);
    }
    /** Throws McoImageV4TooLargeError naming the limit. */
    charge(w) {
      var _a, _b, _c, _d, _e;
      const { limits } = this;
      if (w.figures !== void 0) {
        if (this.figures + w.figures > limits.maxFigures) {
          throw new McoImageV4TooLargeError(`MCOimg v4 image has too many figures (limit ${limits.maxFigures})`);
        }
      }
      if (w.points !== void 0) {
        if (this.points + w.points > limits.maxPathPoints) {
          throw new McoImageV4TooLargeError(`MCOimg v4 image has too many path points (limit ${limits.maxPathPoints})`);
        }
      }
      if (w.textCodePoints !== void 0) {
        if (this.textCodePoints + w.textCodePoints > limits.maxTextCodePoints) {
          throw new McoImageV4TooLargeError(
            `MCOimg v4 image has too much text (limit ${limits.maxTextCodePoints} code points)`
          );
        }
      }
      if (w.rasterLayers !== void 0) {
        if (this.rasterLayers + w.rasterLayers > limits.maxRasterLayers) {
          throw new McoImageV4TooLargeError(`MCOimg v4 image has too many raster layers (limit ${limits.maxRasterLayers})`);
        }
      }
      if (w.rasterPixels !== void 0) {
        if (this.rasterPixels + w.rasterPixels > limits.maxRasterPixels) {
          throw new McoImageV4TooLargeError(`MCOimg v4 raster layers are too large (limit ${limits.maxRasterPixels} pixels)`);
        }
      }
      this.figures += (_a = w.figures) != null ? _a : 0;
      this.points += (_b = w.points) != null ? _b : 0;
      this.textCodePoints += (_c = w.textCodePoints) != null ? _c : 0;
      this.rasterLayers += (_d = w.rasterLayers) != null ? _d : 0;
      this.rasterPixels += (_e = w.rasterPixels) != null ? _e : 0;
    }
    enterGroup() {
      if (this.depth + 1 > this.limits.maxGroupDepth) {
        throw new McoImageV4TooLargeError(`MCOimg v4 groups are nested too deep (limit ${this.limits.maxGroupDepth})`);
      }
      this.depth++;
    }
    leaveGroup() {
      this.depth--;
    }
  };

  // ../meshmonitor-src/src/utils/mcoImage/v4/constants.ts
  var TEXT_PREFIX_V4 = "im4:";
  var OP_END = 0;
  var OP_SET_FILL = 1;
  var OP_SET_STROKE = 2;
  var OP_SET_STROKE_WIDTH = 3;
  var OP_DOT = 4;
  var OP_LINE = 5;
  var OP_RECT = 6;
  var OP_ELLIPSE = 7;
  var OP_RECT_AXIS_ALIGNED = 8;
  var OP_PATH_ABSOLUTE = 9;
  var OP_PATH_DELTA = 10;
  var OP_WAVE = 11;
  var OP_REPEAT_LAST = 12;
  var OP_ELLIPSE_AXIS_ALIGNED = 13;
  var OP_REPEAT_SHORT = 14;
  var OP_EXTENDED = 15;
  var OP_BITS = 4;
  var MODE_BITS = 2;
  var DELTA_WIDTHS = [3, 4, 5, 6];
  var EXT_LINE_DELTA = 0;
  var EXT_LINE_AXIS_DELTA = 1;
  var EXT_AREA_DELTA = 2;
  var EXT_WAVE_DELTA = 3;
  var EXT_PATH_ORTHOGONAL = 4;
  var EXT_PATH_BOUNDS = 5;
  var EXT_PATH_BOUNDS_DELTA = 6;
  var EXT_LINE_AXIS_ABSOLUTE = 7;
  var EXT_ELLIPSE_DEPTH = 8;
  var EXT_REPEAT_BACK = 9;
  var EXT_DOT_RUN = 10;
  var EXT_SET_STYLE = 11;
  var EXT_REPEAT_COLOR_RUN = 12;
  var EXT_GROUP = 13;
  var EXT_RASTER_LAYER = 14;
  var EXT_ESCAPE = 15;
  var EXT_BITS = 4;
  var EXT2_BITS = 4;
  var EXT2_TEXT = 0;
  var TEXT_MASK_BITS = 3;
  var TEXT_ALIGN_BITS = 2;
  var DIMENSION_MODE_SQUARE642 = 0;
  var DIMENSION_MODE_SMALL322 = 1;
  var DIMENSION_MODE_MEDIUM642 = 2;
  var DIMENSION_MODE_EXTENDED2 = 3;
  var COORDINATE_OVERSCAN_MAX = 16;
  var Mode = { vector: 0, mixed: 1, raster: 2, reserved: 3 };
  var MCO_V4_DEFAULT_LIMITS = Object.freeze({
    maxFigures: 4096,
    maxGroupDepth: 16,
    maxPathPoints: 16384,
    maxRasterLayers: 16,
    maxRasterPixels: 262144,
    maxTextCodePoints: 4096
  });

  // ../meshmonitor-src/src/utils/mcoImage/v4/model.ts
  function sameStyle(a, b) {
    return a.fill === b.fill && a.stroke === b.stroke && a.strokeWidth === b.strokeWidth;
  }
  var translatePoint = (p, dx, dy) => ({ x: p.x + dx, y: p.y + dy });
  var weights = /* @__PURE__ */ new WeakMap();
  function codePointCount(text) {
    let n = 0;
    for (const _ of text) n++;
    return n;
  }
  function figureWeight(figure) {
    const cached = weights.get(figure);
    if (cached) return cached;
    let weight;
    switch (figure.kind) {
      case "dot":
        weight = { figures: 1, points: 1, textCodePoints: 0 };
        break;
      case "path":
        weight = { figures: 1, points: figure.points.length, textCodePoints: 0 };
        break;
      case "text":
        weight = { figures: 1, points: 0, textCodePoints: codePointCount(figure.text) };
        break;
      case "group": {
        let figures = 1;
        let points = 0;
        let textCodePoints = 0;
        for (const child of figure.figures) {
          const w = figureWeight(child);
          figures += w.figures;
          points += w.points;
          textCodePoints += w.textCodePoints;
        }
        weight = { figures, points, textCodePoints };
        break;
      }
      default:
        weight = { figures: 1, points: 0, textCodePoints: 0 };
    }
    weights.set(figure, weight);
    return weight;
  }
  function translated(figure, dx, dy) {
    switch (figure.kind) {
      case "dot":
        return { ...figure, point: translatePoint(figure.point, dx, dy) };
      case "line":
        return { ...figure, start: translatePoint(figure.start, dx, dy), end: translatePoint(figure.end, dx, dy) };
      case "rect":
      case "ellipse":
        return {
          ...figure,
          first: translatePoint(figure.first, dx, dy),
          second: translatePoint(figure.second, dx, dy),
          third: translatePoint(figure.third, dx, dy)
        };
      case "path":
        return { ...figure, points: figure.points.map((p) => translatePoint(p, dx, dy)) };
      case "wave":
        return { ...figure, start: translatePoint(figure.start, dx, dy), end: translatePoint(figure.end, dx, dy) };
      case "text":
        return { ...figure, origin: translatePoint(figure.origin, dx, dy) };
      case "raster":
        return { ...figure, x: figure.x + dx, y: figure.y + dy };
      case "group":
        return { ...figure, figures: figure.figures.map((child) => translated(child, dx, dy)) };
    }
  }
  function withStyle(figure, style) {
    switch (figure.kind) {
      case "raster":
        return figure;
      case "group":
        if (sameStyle(style, figure.style)) return { ...figure, style };
        return { ...figure, figures: figure.figures.map((child) => withStyle(child, style)), style };
      default:
        return { ...figure, style };
    }
  }
  var textDefaultWidth = (canvasWidth, originX) => Math.max(1, Math.min(canvasWidth, canvasWidth - originX));
  var textDefaultFontSize = (canvasWidth) => Math.max(1, Math.floor(canvasWidth * 12 / 100));

  // ../meshmonitor-src/src/utils/mcoImage/v4/primitives.ts
  function coordinateMargin(size) {
    return Math.min(COORDINATE_OVERSCAN_MAX, Math.max(1, size + 7 >> 3));
  }
  function coordinateValueCount(size) {
    return size + coordinateMargin(size) * 2;
  }
  function coordinateBits(size) {
    return Math.max(1, bitLength(coordinateValueCount(size) - 1));
  }
  function localCoordinateBits(size) {
    return Math.max(1, bitLength(size - 1));
  }
  function isCoordinateInRange(value, size) {
    const margin = coordinateMargin(size);
    return value >= -margin && value < size + margin;
  }
  function scalarBits(width, height) {
    return Math.max(1, bitLength(Math.max(width, height) - 1));
  }
  function profilePaletteSize(profile) {
    return paletteSize(profile);
  }
  function profileColorBits(profile) {
    return Math.max(1, bitLength(profilePaletteSize(profile) - 1));
  }
  function colorFromProfileRef2(profile, ref) {
    const size = profilePaletteSize(profile);
    if (ref < 0 || ref >= size) {
      throw new McoImageV4InvalidPayloadError(`Color reference ${ref} is outside ${PaletteProfileName[profile]}`);
    }
    return isDynamicProfile(profile) ? DynamicGlobalIndices[profile][ref] : ref;
  }
  function zigZagDecode(value) {
    return (value & 1) === 0 ? value >> 1 : -(value + 1 >> 1);
  }
  var FIXED_BLACK_INDEX = {
    [PaletteProfile.mono]: 1,
    [PaletteProfile.master4]: 3,
    [PaletteProfile.master8]: 2,
    [PaletteProfile.grayscale8]: 7,
    [PaletteProfile.master16]: 2,
    [PaletteProfile.grayscale16]: 15,
    [PaletteProfile.master32]: 3,
    [PaletteProfile.grayscale32]: 31,
    [PaletteProfile.master64]: 7
  };
  function blackIndexFor(profile) {
    if (isDynamicProfile(profile)) {
      for (const globalIndex of DynamicGlobalIndices[profile]) {
        if (DYNAMIC_GLOBAL512_RGB[globalIndex] === 0) return globalIndex;
      }
      throw new McoImageV4InvalidPayloadError(`Dynamic palette ${PaletteProfileName[profile]} has no black color`);
    }
    const index = FIXED_BLACK_INDEX[profile];
    if (index === void 0) {
      throw new McoImageV4InvalidPayloadError(`Palette profile ${PaletteProfileName[profile]} is not fixed`);
    }
    return index;
  }
  function readDimensions2(reader) {
    const mode = reader.readBits(2);
    let width = 0;
    let height = 0;
    switch (mode) {
      case DIMENSION_MODE_SQUARE642:
        width = reader.readBits(6) + 1;
        height = width;
        break;
      case DIMENSION_MODE_SMALL322:
        width = reader.readBits(5) + 1;
        height = reader.readBits(5) + 1;
        if (width === height) {
          throw new McoImageV4InvalidPayloadError("Non-canonical v4 small square dimensions");
        }
        break;
      case DIMENSION_MODE_MEDIUM642:
        width = reader.readBits(6) + 1;
        height = reader.readBits(6) + 1;
        if (width === height || width <= 32 && height <= 32) {
          throw new McoImageV4InvalidPayloadError("Non-canonical v4 medium dimensions");
        }
        break;
      case DIMENSION_MODE_EXTENDED2: {
        const generalRectangle = reader.readBit();
        if (!generalRectangle) {
          width = reader.readBits(8) + 1;
          height = width;
          if (width <= 64) {
            throw new McoImageV4InvalidPayloadError("Non-canonical v4 extended square dimensions");
          }
        } else {
          width = reader.readBits(8) + 1;
          height = reader.readBits(8) + 1;
          if (width === height || width <= 64 && height <= 64) {
            throw new McoImageV4InvalidPayloadError("Non-canonical v4 extended dimensions");
          }
        }
        break;
      }
    }
    return { width, height };
  }
  function readCoordinate(reader, bits, size) {
    const value = reader.readBits(bits);
    if (value >= coordinateValueCount(size)) {
      throw new McoImageV4InvalidPayloadError("MCOimg v4 coordinate is out of range");
    }
    return value - coordinateMargin(size);
  }
  function readLocalCoordinate(reader, bits, size) {
    const value = reader.readBits(bits);
    if (value >= size) {
      throw new McoImageV4InvalidPayloadError("MCOimg v4 coordinate is out of range");
    }
    return value;
  }
  function readPoint(reader, width, height, xBits, yBits) {
    const x = readCoordinate(reader, xBits, width);
    const y = readCoordinate(reader, yBits, height);
    return { x, y };
  }
  function validatePointInPayload(point, width, height) {
    if (!isCoordinateInRange(point.x, width) || !isCoordinateInRange(point.y, height)) {
      throw new McoImageV4InvalidPayloadError("MCOimg v4 coordinate is out of range");
    }
  }
  function validateLocalPointInPayload(point, width, height) {
    if (point.x < 0 || point.x >= width || point.y < 0 || point.y >= height) {
      throw new McoImageV4InvalidPayloadError("MCOimg v4 coordinate is out of range");
    }
  }
  function ellipseThirdFromDepth(first, second, depth) {
    const dx = second.x - first.x;
    const dy = second.y - first.y;
    const lengthSquared = dx * dx + dy * dy;
    if (lengthSquared === 0) return null;
    const length = Math.round(Math.sqrt(lengthSquared));
    if (length * length !== lengthSquared) return null;
    const numeratorX = (first.x + second.x) * length - 2 * dy * depth;
    const numeratorY = (first.y + second.y) * length + 2 * dx * depth;
    const divisor = 2 * length;
    if (numeratorX % divisor !== 0 || numeratorY % divisor !== 0) return null;
    return { x: numeratorX / divisor + 0, y: numeratorY / divisor + 0 };
  }

  // ../meshmonitor-src/src/utils/mcoImage/v4/paths.ts
  function readPath(opcode, reader, style, d, budget) {
    const closed = reader.readBit();
    const shortBits = opcode === OP_PATH_DELTA ? DELTA_WIDTHS[reader.readBits(2)] : null;
    const minimum = closed ? 3 : 2;
    const pointCount = reader.readCompactUint() + minimum;
    const minimumBitsPerPoint = shortBits === null ? d.xBits + d.yBits : 2 * (shortBits + 1);
    if (pointCount - 1 > Math.floor(reader.remainingBits / Math.max(1, minimumBitsPerPoint))) {
      throw new McoImageV4InvalidPayloadError("MCOimg v4 path point count exceeds payload");
    }
    budget.charge({ points: pointCount });
    const points = [readPoint(reader, d.width, d.height, d.xBits, d.yBits)];
    while (points.length < pointCount) {
      const previous = points[points.length - 1];
      if (shortBits === null) {
        points.push(readPoint(reader, d.width, d.height, d.xBits, d.yBits));
      } else {
        const x = readPathComponent(reader, previous.x, shortBits, d.xBits, d.width);
        const y = readPathComponent(reader, previous.y, shortBits, d.yBits, d.height);
        points.push({ x, y });
      }
    }
    return { kind: "path", points, closed, style };
  }
  function readPathComponent(reader, previous, shortBits, absoluteBits, axisSize) {
    const value = reader.readBit() ? readCoordinate(reader, absoluteBits, axisSize) : previous + zigZagDecode(reader.readBits(shortBits));
    if (!isCoordinateInRange(value, axisSize)) {
      throw new McoImageV4InvalidPayloadError("MCOimg v4 path coordinate is out of range");
    }
    return value;
  }
  function readOrthogonalPath(reader, style, d, budget) {
    const closed = reader.readBit();
    const shortBits = DELTA_WIDTHS[reader.readBits(2)];
    const minimum = closed ? 3 : 2;
    const pointCount = reader.readCompactUint() + minimum;
    const points = [readPoint(reader, d.width, d.height, d.xBits, d.yBits)];
    budget.charge({ points: pointCount });
    while (points.length < pointCount) {
      const previous = points[points.length - 1];
      const vertical = reader.readBit();
      const delta = zigZagDecode(reader.readBits(shortBits));
      const point = vertical ? { x: previous.x, y: previous.y + delta } : { x: previous.x + delta, y: previous.y };
      validatePointInPayload(point, d.width, d.height);
      points.push(point);
    }
    return { kind: "path", points, closed, style };
  }
  function readDotRun(reader, style, d, budget) {
    const deltaEncoded = reader.readBit();
    const shortBits = deltaEncoded ? DELTA_WIDTHS[reader.readBits(2)] : null;
    const pointCount = reader.readCompactUint() + 2;
    const points = [readPoint(reader, d.width, d.height, d.xBits, d.yBits)];
    budget.charge({ figures: pointCount, points: pointCount });
    while (points.length < pointCount) {
      if (shortBits === null) {
        points.push(readPoint(reader, d.width, d.height, d.xBits, d.yBits));
        continue;
      }
      const previous = points[points.length - 1];
      const point = {
        x: previous.x + zigZagDecode(reader.readBits(shortBits)),
        y: previous.y + zigZagDecode(reader.readBits(shortBits))
      };
      validatePointInPayload(point, d.width, d.height);
      points.push(point);
    }
    return points.map((point) => ({ kind: "dot", point, style }));
  }
  function readBounds(reader, d) {
    const origin = readPoint(reader, d.width, d.height, d.xBits, d.yBits);
    const boundsWidth = reader.readBits(d.xBits) + 1;
    const boundsHeight = reader.readBits(d.yBits) + 1;
    if (!isCoordinateInRange(origin.x + boundsWidth - 1, d.width) || !isCoordinateInRange(origin.y + boundsHeight - 1, d.height)) {
      throw new McoImageV4InvalidPayloadError("MCOimg v4 path bounds are outside the coordinate range");
    }
    return { origin, boundsWidth, boundsHeight };
  }
  function readBoundsPath(reader, style, d, budget) {
    const closed = reader.readBit();
    const minimum = closed ? 3 : 2;
    const pointCount = reader.readCompactUint() + minimum;
    const { origin, boundsWidth, boundsHeight } = readBounds(reader, d);
    const localXBits = localCoordinateBits(boundsWidth);
    const localYBits = localCoordinateBits(boundsHeight);
    budget.charge({ points: pointCount });
    const points = [];
    while (points.length < pointCount) {
      points.push({
        x: origin.x + readLocalCoordinate(reader, localXBits, boundsWidth),
        y: origin.y + readLocalCoordinate(reader, localYBits, boundsHeight)
      });
    }
    return { kind: "path", points, closed, style };
  }
  function readBoundsDeltaPath(reader, style, d, budget) {
    const closed = reader.readBit();
    const shortBits = DELTA_WIDTHS[reader.readBits(2)];
    const minimum = closed ? 3 : 2;
    const pointCount = reader.readCompactUint() + minimum;
    const { origin, boundsWidth, boundsHeight } = readBounds(reader, d);
    const localXBits = localCoordinateBits(boundsWidth);
    const localYBits = localCoordinateBits(boundsHeight);
    const first = {
      x: readLocalCoordinate(reader, localXBits, boundsWidth),
      y: readLocalCoordinate(reader, localYBits, boundsHeight)
    };
    budget.charge({ points: pointCount });
    const localPoints = [first];
    while (localPoints.length < pointCount) {
      const previous = localPoints[localPoints.length - 1];
      const point = {
        x: previous.x + zigZagDecode(reader.readBits(shortBits)),
        y: previous.y + zigZagDecode(reader.readBits(shortBits))
      };
      validateLocalPointInPayload(point, boundsWidth, boundsHeight);
      localPoints.push(point);
    }
    const points = localPoints.map((point) => ({ x: origin.x + point.x, y: origin.y + point.y }));
    return { kind: "path", points, closed, style };
  }
  function readPointDeltaSequence(reader, count, d) {
    const shortBits = DELTA_WIDTHS[reader.readBits(2)];
    const points = [readPoint(reader, d.width, d.height, d.xBits, d.yBits)];
    while (points.length < count) {
      const previous = points[points.length - 1];
      const point = {
        x: previous.x + zigZagDecode(reader.readBits(shortBits)),
        y: previous.y + zigZagDecode(reader.readBits(shortBits))
      };
      validatePointInPayload(point, d.width, d.height);
      points.push(point);
    }
    return points;
  }

  // ../meshmonitor-src/src/utils/mcoImage/v4/raster.ts
  function readRasterLayer(reader, profile, d, budget) {
    const origin = readPoint(reader, d.width, d.height, d.xBits, d.yBits);
    const v3HeaderHigh = reader.readBits(4);
    const payloadLength = reader.readCompactUint();
    if (payloadLength < 2) {
      throw new McoImageV4InvalidPayloadError("MCOimg v4 raster layer payload too short");
    }
    const payload = reader.readBytes(payloadLength);
    budget.charge({ figures: 1, rasterLayers: 1 });
    const body = new Uint8Array(payload.length + 1);
    body[0] = v3HeaderHigh << 4 | profile;
    body.set(payload, 1);
    let image;
    try {
      image = decodeV3BodyWithoutNonce(body);
    } catch (error) {
      if (error instanceof McoImageV3CodecError) throw new McoImageV4InvalidPayloadError(error.message);
      throw error;
    }
    if (image.paletteProfile !== profile) {
      throw new McoImageV4InvalidPayloadError("MCOimg v4 raster layer palette profile mismatch");
    }
    budget.charge({ rasterPixels: image.width * image.height });
    return {
      kind: "raster",
      x: origin.x,
      y: origin.y,
      width: image.width,
      height: image.height,
      pixels: image.pixels,
      transparentColor: image.transparentColor,
      rgba: v3ToRgba(image)
    };
  }

  // ../meshmonitor-src/src/utils/mcoImage/mcotxt/bitReader.ts
  var McotxtBitReader = class {
    constructor(data, bitLength2) {
      __publicField(this, "data");
      __publicField(this, "bitLength");
      __publicField(this, "bitIndex", 0);
      if (!Number.isInteger(bitLength2) || bitLength2 < 0 || bitLength2 > data.length * 8) {
        throw new McotxtCodecError("invalidInput", "Invalid bitLength");
      }
      this.data = data;
      this.bitLength = bitLength2;
    }
    get remainingBits() {
      return this.bitLength - this.bitIndex;
    }
    readBit() {
      return this.readBits(1);
    }
    readBits(count) {
      if (count < 0 || count > 32) {
        throw new McotxtCodecError("invalidInput", "Invalid bit field length");
      }
      if (this.bitIndex + count > this.bitLength) {
        throw new McotxtCodecError("unexpectedEnd", "Unexpected end of MCOtxt bitstream");
      }
      let value = 0;
      for (let i = 0; i < count; i++) {
        const byte = this.data[this.bitIndex >> 3];
        const bit = byte >> 7 - (this.bitIndex & 7) & 1;
        value = value * 2 + bit;
        this.bitIndex++;
      }
      return value;
    }
  };

  // ../meshmonitor-src/src/utils/mcoImage/mcotxt/tables.ts
  var MCOTXT_LANGUAGE_CODES = ["en", "ru", "fr", "de", "it", "uk", "be"];
  var MCOTXT_PUNCTUATION = [
    32,
    46,
    44,
    33,
    63,
    58,
    59,
    45,
    8212,
    95,
    39,
    34,
    171,
    187,
    8220,
    8221,
    8222,
    8216,
    8217,
    40,
    41,
    91,
    93,
    47,
    92,
    64,
    35,
    37,
    38,
    43,
    61,
    10
  ];
  var codePoints = (text) => Array.from(text, (symbol) => symbol.codePointAt(0));
  function fail(message) {
    throw new McotxtCodecError("invalidInput", message);
  }
  function makeModel(id, hash, primary, extension, upper, lower, start, afterPunct, rows) {
    const symbols = codePoints(primary + extension);
    const upperRunes = codePoints(upper);
    const lowerRunes = codePoints(lower);
    if (rows.length !== symbols.length * 4 || upperRunes.length !== lowerRunes.length) {
      fail("Invalid embedded model " + MCOTXT_LANGUAGE_CODES[id]);
    }
    const resolved = (index) => {
      const rune = symbols[index];
      if (rune === void 0) fail("Invalid TOP4 row");
      return rune;
    };
    const tableRows = [];
    for (let i = 0; i < rows.length; i += 4) {
      const row = rows.slice(i, i + 4).map(resolved);
      if (new Set(row).size !== 4) {
        fail("Invalid TOP4 row");
      }
      tableRows.push(row);
    }
    return {
      id,
      hash,
      symbols,
      primary: codePoints(primary),
      extension: codePoints(extension),
      indexes: new Map(symbols.map((rune, index) => [rune, index])),
      lowerToUpper: new Map(lowerRunes.map((rune, index) => [rune, upperRunes[index]])),
      start: start.map(resolved),
      afterPunct: afterPunct.map(resolved),
      rows: tableRows,
      source: { primary, extension, upper, lower, start, afterPunct, rows }
    };
  }
  var MCOTXT_GEN0_MODELS = [
    makeModel(
      0,
      "55988b3bb2a000adf6e768a8541df5a25fec1628b4ec661a10b577e3af8b3770",
      " odailrmytcpwsfghbnekuvx1j3284z5",
      "q6790",
      "ABCDEFGHIJKLMNOPQRSTUVWXYZ",
      "abcdefghijklmnopqrstuvwxyz",
      [16, 7, 9, 4],
      [0, 13, 9, 7],
      [
        9,
        3,
        4,
        13,
        18,
        6,
        0,
        21,
        0,
        1,
        19,
        3,
        18,
        9,
        5,
        0,
        18,
        9,
        13,
        0,
        5,
        1,
        0,
        19,
        19,
        0,
        18,
        1,
        19,
        1,
        0,
        3,
        0,
        1,
        19,
        13,
        0,
        16,
        1,
        19,
        1,
        16,
        3,
        19,
        19,
        13,
        0,
        1,
        19,
        4,
        3,
        0,
        0,
        9,
        19,
        16,
        0,
        1,
        6,
        4,
        0,
        1,
        16,
        19,
        19,
        3,
        1,
        4,
        19,
        21,
        1,
        3,
        15,
        0,
        4,
        19,
        0,
        6,
        13,
        18,
        19,
        0,
        13,
        4,
        9,
        13,
        0,
        6,
        19,
        4,
        29,
        3,
        0,
        9,
        11,
        4,
        36,
        0,
        31,
        27,
        21,
        1,
        3,
        19,
        0,
        36,
        33,
        2,
        0,
        27,
        31,
        36,
        0,
        7,
        33,
        36,
        0,
        36,
        29,
        33,
        19,
        30,
        8,
        4,
        0,
        36,
        33,
        27,
        21,
        0,
        7,
        9,
        0,
        36,
        35,
        28,
        0,
        5,
        10,
        6,
        0,
        33,
        2,
        35,
        0,
        36,
        7,
        35
      ]
    ),
    makeModel(
      1,
      "d123c4978a635bf1b26fe37261b7e96a0206b3ba15b2a80542e560f00d1eb193",
      " смуркелниятбдвгчазоыпйхжшюьэщцф",
      "123ё4587690ъ",
      "ЁАБВГДЕЖЗИЙКЛМНОПРСТУФХЦЧШЩЪЫЬЭЮЯ",
      "ёабвгдежзийклмнопрстуфхцчшщъыьэюя",
      [21, 8, 0, 13],
      [0, 11, 32, 5],
      [
        8,
        21,
        1,
        14,
        11,
        6,
        0,
        19,
        0,
        6,
        19,
        17,
        0,
        11,
        13,
        24,
        19,
        17,
        6,
        9,
        19,
        17,
        0,
        9,
        0,
        11,
        8,
        4,
        9,
        27,
        19,
        6,
        17,
        19,
        6,
        9,
        0,
        11,
        8,
        7,
        0,
        11,
        18,
        7,
        19,
        17,
        0,
        27,
        19,
        4,
        20,
        6,
        17,
        19,
        6,
        9,
        0,
        6,
        17,
        19,
        19,
        13,
        17,
        9,
        6,
        11,
        17,
        9,
        0,
        7,
        5,
        11,
        17,
        0,
        8,
        9,
        0,
        11,
        13,
        14,
        0,
        22,
        25,
        7,
        19,
        4,
        9,
        17,
        0,
        11,
        16,
        5,
        19,
        0,
        17,
        3,
        6,
        8,
        13,
        9,
        6,
        9,
        17,
        5,
        0,
        11,
        16,
        1,
        0,
        8,
        5,
        1,
        11,
        5,
        8,
        7,
        6,
        17,
        35,
        9,
        9,
        6,
        17,
        0,
        9,
        19,
        7,
        6,
        0,
        42,
        32,
        36,
        0,
        42,
        37,
        33,
        0,
        42,
        34,
        33,
        0,
        11,
        2,
        7,
        0,
        42,
        34,
        37,
        0,
        42,
        37,
        40,
        0,
        40,
        42,
        33,
        0,
        39,
        42,
        37,
        0,
        37,
        38,
        42,
        0,
        41,
        42,
        37,
        0,
        42,
        2,
        5,
        6,
        10,
        35,
        9
      ]
    ),
    makeModel(
      2,
      "910c5821a202a9b35313a9b939355f09d1c4293fe2ed246fed0123639d379ccb",
      " utcmrloieasnvpéjbdghfqyçàk2x15z",
      "4w376è08ê9ôîùûüëœâæïÿ",
      "ABCDEFGHIJKLMNOPQRSTUVWXYZÀÂÆÇÈÉÊËÎÏÔÙÛÜŒŸ",
      "abcdefghijklmnopqrstuvwxyzàâæçèéêëîïôùûüœÿ",
      [17, 11, 2, 3],
      [0, 10, 9, 12],
      [
        18,
        14,
        6,
        11,
        5,
        0,
        2,
        8,
        0,
        9,
        8,
        7,
        7,
        20,
        9,
        10,
        9,
        10,
        7,
        8,
        0,
        9,
        10,
        7,
        9,
        10,
        6,
        0,
        12,
        1,
        8,
        5,
        0,
        11,
        12,
        5,
        0,
        11,
        12,
        5,
        8,
        0,
        12,
        11,
        0,
        2,
        9,
        10,
        0,
        2,
        9,
        11,
        9,
        7,
        8,
        10,
        10,
        7,
        9,
        5,
        2,
        0,
        9,
        14,
        9,
        7,
        1,
        10,
        7,
        8,
        6,
        9,
        9,
        8,
        0,
        1,
        9,
        5,
        10,
        12,
        9,
        7,
        10,
        0,
        10,
        5,
        8,
        7,
        1,
        0,
        22,
        5,
        0,
        9,
        7,
        2,
        10,
        1,
        7,
        0,
        0,
        9,
        11,
        10,
        0,
        9,
        10,
        8,
        0,
        38,
        29,
        41,
        0,
        9,
        2,
        7,
        0,
        34,
        29,
        35,
        0,
        38,
        41,
        27,
        0,
        10,
        9,
        8,
        0,
        41,
        32,
        34,
        8,
        9,
        10,
        7,
        0,
        34,
        32,
        39,
        34,
        29,
        38,
        0,
        0,
        39,
        27,
        32,
        11,
        5,
        2,
        4,
        0,
        38,
        36,
        35,
        0,
        36,
        4,
        21,
        2,
        4,
        13,
        0,
        0,
        10,
        21,
        9,
        2,
        6,
        14,
        0,
        12,
        2,
        6,
        3,
        0,
        9,
        11,
        10,
        5,
        0,
        9,
        11,
        5,
        0,
        9,
        11,
        6,
        0,
        9,
        11,
        8,
        0,
        9,
        11,
        0,
        9,
        11,
        10,
        0,
        9,
        11,
        10,
        0,
        9,
        11,
        10,
        0,
        9,
        11,
        10
      ]
    ),
    makeModel(
      3,
      "00b971288fee56f37535ce03b4ac0d8ebddfc12ecbd5ef282ab4b0f4a659f451",
      " stbhoglimnruwkfecadzpüvjöä132y5",
      "94678ßx0q",
      "ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÜẞ",
      "abcdefghijklmnopqrstuvwxyzäöüß",
      [6, 9, 4, 19],
      [0, 3, 19, 18],
      [
        18,
        19,
        9,
        8,
        0,
        2,
        16,
        17,
        0,
        16,
        18,
        2,
        16,
        8,
        18,
        0,
        0,
        18,
        16,
        2,
        11,
        8,
        10,
        21,
        16,
        12,
        11,
        0,
        7,
        16,
        8,
        0,
        10,
        17,
        16,
        2,
        5,
        16,
        8,
        18,
        0,
        19,
        16,
        18,
        0,
        16,
        6,
        18,
        1,
        2,
        10,
        11,
        16,
        8,
        18,
        5,
        16,
        5,
        18,
        0,
        16,
        18,
        0,
        11,
        10,
        11,
        0,
        8,
        4,
        14,
        5,
        0,
        12,
        10,
        7,
        17,
        16,
        18,
        0,
        8,
        12,
        16,
        2,
        0,
        1,
        16,
        21,
        15,
        37,
        11,
        3,
        17,
        5,
        16,
        8,
        12,
        16,
        18,
        5,
        12,
        10,
        11,
        7,
        6,
        2,
        26,
        12,
        10,
        0,
        39,
        27,
        29,
        0,
        27,
        39,
        36,
        0,
        39,
        35,
        28,
        2,
        0,
        16,
        5,
        0,
        39,
        4,
        35,
        0,
        4,
        39,
        36,
        0,
        35,
        39,
        34,
        0,
        27,
        28,
        34,
        0,
        28,
        27,
        33,
        0,
        27,
        28,
        34,
        16,
        0,
        2,
        8,
        0,
        8,
        2,
        16,
        0,
        39,
        34,
        35,
        12,
        0,
        2,
        1
      ]
    ),
    makeModel(
      4,
      "f6d073a1d6ae6344eaac445b86fb8a454b276a740fd40651956b1ff28f5af270",
      " tlmpuircsgveoandbhzfqè1324wk768",
      "5yàì9ò0ùjéxíóú",
      "ABCDEFGHIJKLMNOPQRSTUVWXYZÀÈÉÌÍÒÓÙÚ",
      "abcdefghijklmnopqrstuvwxyzàèéìíòóùú",
      [17, 8, 9, 6],
      [0, 6, 14, 7],
      [
        14,
        9,
        16,
        8,
        12,
        6,
        13,
        1,
        14,
        0,
        12,
        6,
        12,
        6,
        14,
        13,
        12,
        13,
        9,
        7,
        13,
        15,
        1,
        14,
        0,
        13,
        14,
        15,
        12,
        14,
        6,
        13,
        13,
        6,
        18,
        12,
        12,
        14,
        1,
        6,
        6,
        10,
        7,
        14,
        12,
        14,
        13,
        6,
        0,
        7,
        15,
        9,
        0,
        15,
        7,
        4,
        0,
        15,
        2,
        7,
        13,
        0,
        14,
        1,
        14,
        6,
        13,
        12,
        5,
        12,
        6,
        14,
        13,
        12,
        6,
        14,
        6,
        14,
        19,
        13,
        14,
        6,
        12,
        13,
        5,
        1,
        0,
        7,
        0,
        13,
        14,
        6,
        0,
        38,
        25,
        14,
        0,
        17,
        24,
        18,
        0,
        38,
        31,
        36,
        0,
        36,
        32,
        18,
        6,
        14,
        0,
        12,
        0,
        6,
        7,
        5,
        24,
        0,
        20,
        32,
        0,
        23,
        31,
        32,
        0,
        30,
        17,
        20,
        0,
        38,
        23,
        30,
        1,
        0,
        10,
        9,
        0,
        13,
        14,
        6,
        0,
        14,
        15,
        13,
        0,
        13,
        23,
        25,
        0,
        12,
        13,
        14,
        0,
        38,
        25,
        30,
        0,
        13,
        14,
        6,
        15,
        13,
        0,
        14,
        0,
        13,
        14,
        6,
        0,
        8,
        5,
        16,
        0,
        13,
        14,
        6,
        0,
        13,
        14,
        6,
        0,
        13,
        14,
        6
      ]
    ),
    makeModel(
      5,
      "949992c57156526843cdb9634c5c14bee23218878f116ef90be2a8497274c131",
      " ксрімунзблдоияаетвшчйгпжюцхєщфї",
      "23ь14586709ґ",
      "ЄІЇАБВГДЕЖЗИЙКЛМНОПРСТУФХЦЧШЩЬЮЯҐ",
      "єіїабвгдежзийклмнопрстуфхцчшщьюяґ",
      [0, 17, 7, 11],
      [0, 37, 41, 35],
      [
        23,
        18,
        7,
        17,
        12,
        15,
        13,
        6,
        17,
        34,
        14,
        23,
        12,
        15,
        16,
        13,
        0,
        11,
        7,
        10,
        12,
        15,
        0,
        16,
        0,
        18,
        17,
        10,
        15,
        12,
        16,
        4,
        15,
        0,
        7,
        4,
        6,
        15,
        12,
        4,
        16,
        34,
        13,
        14,
        12,
        15,
        16,
        6,
        0,
        5,
        18,
        11,
        0,
        18,
        17,
        2,
        0,
        1,
        17,
        18,
        0,
        7,
        17,
        10,
        0,
        7,
        3,
        5,
        15,
        13,
        12,
        34,
        0,
        15,
        13,
        4,
        13,
        12,
        16,
        6,
        13,
        15,
        16,
        12,
        0,
        7,
        17,
        12,
        12,
        15,
        4,
        3,
        3,
        12,
        4,
        16,
        16,
        7,
        0,
        13,
        0,
        28,
        17,
        18,
        16,
        4,
        25,
        14,
        0,
        12,
        13,
        17,
        0,
        17,
        5,
        11,
        12,
        16,
        15,
        6,
        4,
        12,
        15,
        17,
        0,
        27,
        31,
        7,
        0,
        32,
        39,
        41,
        0,
        32,
        33,
        41,
        0,
        7,
        1,
        2,
        32,
        41,
        0,
        37,
        0,
        33,
        40,
        41,
        0,
        18,
        41,
        32,
        41,
        0,
        39,
        32,
        38,
        0,
        32,
        33,
        0,
        41,
        1,
        5,
        0,
        41,
        1,
        5,
        39,
        0,
        42,
        22,
        0,
        12,
        15,
        7
      ]
    ),
    makeModel(
      6,
      "dd23c2b82288e0a4452f237ccd905055974779e3cc5cc6f3d03be1b24e5bb1fd",
      " клмсервнядутчопзыйгбжашюхьэ2фц1",
      "4ё3685709іў",
      "ЁІЎАБВГДЕЖЗЙКЛМНОПРСТУФХЦЧШЫЬЭЮЯ",
      "ёіўабвгдежзйклмнопрстуфхцчшыьэюя",
      [0, 12, 8, 5],
      [0, 12, 28, 38],
      [
        8,
        15,
        7,
        4,
        22,
        14,
        0,
        2,
        14,
        26,
        0,
        22,
        14,
        0,
        5,
        22,
        12,
        0,
        5,
        14,
        0,
        12,
        8,
        6,
        14,
        22,
        5,
        11,
        0,
        22,
        5,
        14,
        22,
        14,
        5,
        11,
        0,
        12,
        16,
        8,
        5,
        14,
        22,
        11,
        0,
        12,
        21,
        4,
        14,
        22,
        0,
        26,
        5,
        22,
        12,
        8,
        0,
        10,
        20,
        12,
        14,
        6,
        22,
        5,
        22,
        0,
        8,
        14,
        0,
        18,
        2,
        12,
        0,
        12,
        1,
        4,
        14,
        6,
        10,
        22,
        14,
        17,
        11,
        6,
        5,
        8,
        11,
        22,
        0,
        2,
        4,
        12,
        5,
        26,
        22,
        12,
        13,
        0,
        12,
        10,
        14,
        0,
        22,
        16,
        0,
        8,
        23,
        12,
        12,
        1,
        29,
        7,
        0,
        28,
        39,
        32,
        14,
        22,
        29,
        11,
        5,
        22,
        7,
        17,
        39,
        37,
        0,
        31,
        0,
        37,
        36,
        39,
        0,
        12,
        3,
        14,
        0,
        39,
        28,
        32,
        0,
        36,
        38,
        40,
        35,
        0,
        37,
        14,
        0,
        39,
        35,
        4,
        0,
        35,
        28,
        37,
        39,
        0,
        28,
        37,
        39,
        0,
        3,
        34,
        0,
        14,
        5,
        22,
        0,
        14,
        5,
        22
      ]
    )
  ];
  var MCOTXT_GENERATIONS = /* @__PURE__ */ new Set([0]);

  // ../meshmonitor-src/src/utils/mcoImage/mcotxt/decoder.ts
  var VERSION = 1;
  var HEADER_FIELD_BITS = 3;
  var HEADER_FIELD_ESCAPE = 7;
  var HEADER_FIELD_ESCAPE_BITS = 8;
  var LANGUAGE_BITS = 3;
  var RAW_UTF8_PADDING_BITS = 4;
  var PRIMARY_LIMIT = 32;
  var EXTENSION_LIMIT = 32;
  var UTF8_RUN_LENGTH_BITS = 5;
  var LANGUAGE_NONE_WIRE_ID = 7;
  var EXTENDED_LANGUAGE_HEADER_WIRE_ID = 7;
  var EXTENDED_LANGUAGE_PAIR8_FORMAT = 0;
  var RAW_UTF8_HEADER_FORMAT = 1;
  var GLOBAL_LANGUAGE_NONE_ID = 255;
  var SPACE = 32;
  var LINE_FEED = 10;
  var SWITCH_OTHER_LANGUAGE_SUBOPCODE = 0;
  var RESET_CONTEXT_SUBOPCODE = 1;
  var UTF8_RUN_SUBOPCODE = 2;
  var TOGGLE_CASE_MODE_SUBOPCODE = 3;
  function languageFromId(value) {
    return value >= 0 && value < MCOTXT_LANGUAGE_CODES.length ? value : null;
  }
  function readHeaderField(reader) {
    const inline = reader.readBits(HEADER_FIELD_BITS);
    if (inline !== HEADER_FIELD_ESCAPE) return inline;
    return HEADER_FIELD_ESCAPE + reader.readBits(HEADER_FIELD_ESCAPE_BITS);
  }
  function readHeader(reader) {
    const languageAInline = reader.readBits(LANGUAGE_BITS);
    const languageBInlineOrFormat = reader.readBits(LANGUAGE_BITS);
    if (languageAInline !== EXTENDED_LANGUAGE_HEADER_WIRE_ID) {
      const languageA2 = languageFromId(languageAInline);
      if (languageA2 === null) {
        throw new McotxtCodecError("unknownLanguage", "Invalid MCOtxt Language A");
      }
      const languageB2 = languageFromId(languageBInlineOrFormat);
      if (languageBInlineOrFormat !== LANGUAGE_NONE_WIRE_ID && languageB2 === null) {
        throw new McotxtCodecError("unknownLanguage", "Invalid MCOtxt Language B");
      }
      return { mode: "mcotxt", languageA: languageA2, languageB: languageB2 };
    }
    if (languageBInlineOrFormat === RAW_UTF8_HEADER_FORMAT) {
      return { mode: "rawUtf8", languageA: null, languageB: null };
    }
    if (languageBInlineOrFormat !== EXTENDED_LANGUAGE_PAIR8_FORMAT) {
      throw new McotxtCodecError("unsupportedExtendedHeader", "Unsupported MCOtxt extended language header");
    }
    const languageAGlobal = reader.readBits(8);
    const languageBGlobal = reader.readBits(8);
    if (languageAGlobal === GLOBAL_LANGUAGE_NONE_ID) {
      throw new McotxtCodecError("unknownLanguage", "MCOtxt extended Language A cannot be NONE");
    }
    const languageA = languageForGlobalId(languageAGlobal);
    const languageB = languageForGlobalId(languageBGlobal);
    if (languageA === null || languageBGlobal !== GLOBAL_LANGUAGE_NONE_ID && languageB === null) {
      throw new McotxtCodecError("unknownLanguage", "Unknown MCOtxt global language ID");
    }
    return { mode: "mcotxt", languageA, languageB };
  }
  function languageForGlobalId(globalId) {
    if (globalId === GLOBAL_LANGUAGE_NONE_ID) return null;
    return languageFromId(globalId);
  }
  function modelSetForGeneration(generation) {
    if (!MCOTXT_GENERATIONS.has(generation)) {
      throw new McotxtCodecError(
        "unsupportedModelGeneration",
        `MCOtxt model generation ${generation} is not available in this build`
      );
    }
    return MCOTXT_GEN0_MODELS;
  }
  function decodeStrictUtf8(bytes, code, label) {
    try {
      return new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes);
    } catch (error) {
      const reason = error instanceof Error ? error.message : String(error);
      throw new McotxtCodecError(code, `Invalid MCOtxt ${label} bytes: ${reason}`);
    }
  }
  function readRawUtf8Payload(reader) {
    const padding = reader.readBits(RAW_UTF8_PADDING_BITS);
    if (padding !== 0) {
      throw new McotxtCodecError("invalidRawUtf8", "MCOtxt RAW_UTF8 padding bits must be zero");
    }
    if (reader.remainingBits % 8 !== 0) {
      throw new McotxtCodecError("invalidRawUtf8", "MCOtxt RAW_UTF8 payload must be byte-aligned");
    }
    const bytes = new Uint8Array(Math.floor(reader.remainingBits / 8));
    for (let i = 0; i < bytes.length; i++) {
      bytes[i] = reader.readBits(8);
    }
    return decodeStrictUtf8(bytes, "invalidRawUtf8", "RAW_UTF8");
  }
  function readTop4Rank(reader) {
    if (reader.readBit() === 0) return 0;
    if (reader.readBit() === 0) return 1;
    return reader.readBit() === 0 ? 2 : 3;
  }
  function top4ForContext(model, kind, previousRune) {
    if (kind === "start") return model.start;
    if (kind === "afterPunctuation") return model.afterPunct;
    if (previousRune === null) return [];
    const index = model.indexes.get(previousRune);
    if (index === void 0) return [];
    const row = model.rows[index];
    return row === void 0 ? [] : row;
  }
  function stringFromRunes(runes) {
    const parts = [];
    for (let i = 0; i < runes.length; i += 4096) {
      parts.push(String.fromCodePoint(...runes.slice(i, i + 4096)));
    }
    return parts.join("");
  }
  function decodeMcotxtStream(data, bitLength2) {
    const reader = new McotxtBitReader(data, bitLength2);
    const receivedVersion = readHeaderField(reader);
    if (receivedVersion !== VERSION) {
      throw new McotxtCodecError("unknownVersion", `Unsupported MCOtxt version ${receivedVersion}`);
    }
    const generation = readHeaderField(reader);
    const header = readHeader(reader);
    if (header.mode === "rawUtf8") {
      const text = readRawUtf8Payload(reader);
      return { text, mode: "rawUtf8", modelGeneration: generation, languageA: null, languageB: null };
    }
    const models = modelSetForGeneration(generation);
    const languageA = header.languageA;
    const languageB = header.languageB;
    if (languageA === null || models[languageA] === void 0 || languageB !== null && models[languageB] === void 0) {
      throw new McotxtCodecError(
        "modelUnavailable",
        "MCOtxt payload requires a language model unavailable in this build"
      );
    }
    let currentLanguage = languageA;
    let contextKind = "start";
    let previousRune = null;
    let shift = false;
    let capsMode = false;
    const output = [];
    const currentModel = () => {
      const model = models[currentLanguage];
      if (model === void 0) {
        throw new McotxtCodecError("unknownLanguage", "Language token without active MCOtxt language");
      }
      return model;
    };
    const emitLanguageRune = (model, rune) => {
      const uppercaseRune = model.lowerToUpper.get(rune);
      if (shift && uppercaseRune === void 0) {
        throw new McotxtCodecError("invalidShift", "MCOtxt SHIFT cannot be applied to this symbol");
      }
      const makeUppercase = uppercaseRune !== void 0 && capsMode !== shift;
      output.push(makeUppercase ? uppercaseRune : rune);
      contextKind = "symbol";
      previousRune = rune;
      shift = false;
    };
    const assertNoPendingShiftBeforeControl = () => {
      if (!shift) return;
      throw new McotxtCodecError("invalidShift", "MCOtxt SHIFT must be followed by a language symbol");
    };
    while (reader.remainingBits > 0) {
      if (reader.readBit() === 0) {
        const rank = readTop4Rank(reader);
        const model = currentModel();
        const predictions = top4ForContext(model, contextKind, previousRune);
        if (rank >= predictions.length) {
          throw new McotxtCodecError("invalidTop4Reference", "Invalid MCOtxt TOP4 reference");
        }
        emitLanguageRune(model, predictions[rank]);
        continue;
      }
      if (reader.readBit() === 0) {
        const primaryId = reader.readBits(5);
        const model = currentModel();
        if (primaryId >= PRIMARY_LIMIT || primaryId >= model.primary.length) {
          throw new McotxtCodecError("invalidPrimaryId", "Invalid MCOtxt primary literal");
        }
        emitLanguageRune(model, model.primary[primaryId]);
        continue;
      }
      if (reader.readBit() === 0) {
        assertNoPendingShiftBeforeControl();
        const punctuationId = reader.readBits(5);
        if (punctuationId >= MCOTXT_PUNCTUATION.length) {
          throw new McotxtCodecError("invalidPunctuationId", "Invalid MCOtxt punctuation literal");
        }
        const rune = MCOTXT_PUNCTUATION[punctuationId];
        output.push(rune);
        if (rune === SPACE) {
          if (contextKind === "symbol") {
          } else {
            contextKind = "start";
            previousRune = null;
          }
        } else if (rune === LINE_FEED) {
          contextKind = "start";
          previousRune = null;
        } else {
          contextKind = "afterPunctuation";
          previousRune = null;
        }
        continue;
      }
      if (reader.readBit() === 0) {
        const extensionId = reader.readBits(5);
        const model = currentModel();
        if (extensionId >= EXTENSION_LIMIT || extensionId >= model.extension.length) {
          throw new McotxtCodecError("invalidExtensionId", "Invalid MCOtxt extension literal");
        }
        emitLanguageRune(model, model.extension[extensionId]);
        continue;
      }
      if (reader.readBit() === 0) {
        if (shift) {
          throw new McotxtCodecError("invalidShift", "Duplicate MCOtxt SHIFT");
        }
        shift = true;
        continue;
      }
      if (reader.readBit() === 0) {
        assertNoPendingShiftBeforeControl();
        if (languageB === null) {
          throw new McotxtCodecError("toggleWithoutLanguageB", "MCOtxt TOGGLE_LANGUAGE without Language B");
        }
        if (currentLanguage === languageA) {
          currentLanguage = languageB;
        } else if (currentLanguage === languageB) {
          currentLanguage = languageA;
        } else {
          throw new McotxtCodecError("toggleWithoutLanguageB", "MCOtxt TOGGLE_LANGUAGE outside A/B context");
        }
        previousRune = null;
        contextKind = "start";
        continue;
      }
      assertNoPendingShiftBeforeControl();
      const subopcode = reader.readBits(3);
      switch (subopcode) {
        case SWITCH_OTHER_LANGUAGE_SUBOPCODE: {
          const globalId = reader.readBits(8);
          const language = languageForGlobalId(globalId);
          if (globalId === GLOBAL_LANGUAGE_NONE_ID || language === null) {
            throw new McotxtCodecError("invalidOtherLanguage", "Invalid MCOtxt SWITCH_OTHER_LANGUAGE");
          }
          if (models[language] === void 0) {
            throw new McotxtCodecError(
              "modelUnavailable",
              "MCOtxt SWITCH_OTHER_LANGUAGE references an unavailable model"
            );
          }
          currentLanguage = language;
          previousRune = null;
          contextKind = "start";
          break;
        }
        case RESET_CONTEXT_SUBOPCODE:
          previousRune = null;
          contextKind = "start";
          break;
        case UTF8_RUN_SUBOPCODE: {
          const length = reader.readBits(UTF8_RUN_LENGTH_BITS) + 1;
          const bytes = new Uint8Array(length);
          for (let i = 0; i < length; i++) {
            bytes[i] = reader.readBits(8);
          }
          const text = decodeStrictUtf8(bytes, "invalidUtf8Fallback", "UTF8_RUN");
          for (const symbol of text) output.push(symbol.codePointAt(0));
          previousRune = null;
          contextKind = "start";
          break;
        }
        case TOGGLE_CASE_MODE_SUBOPCODE:
          capsMode = !capsMode;
          break;
        default:
          throw new McotxtCodecError("unknownExtendedControl", "Unknown MCOtxt extended control");
      }
    }
    if (shift) {
      throw new McotxtCodecError("invalidShift", "MCOtxt stream ends after SHIFT");
    }
    return {
      text: stringFromRunes(output),
      mode: "mcotxt",
      modelGeneration: generation,
      languageA: MCOTXT_LANGUAGE_CODES[languageA],
      languageB: languageB === null ? null : MCOTXT_LANGUAGE_CODES[languageB]
    };
  }

  // ../meshmonitor-src/src/utils/mcoImage/v4/text.ts
  var ALIGNS = ["left", "center", "right"];
  function readMcotxtBits(reader, bitLength2) {
    if (bitLength2 > reader.remainingBits) {
      throw new McoImageV4InvalidPayloadError("Unexpected end of v4 bits");
    }
    const bytes = new Uint8Array(bitLength2 + 7 >> 3);
    for (let index = 0; index < bitLength2; index++) {
      if (reader.readBits(1) !== 0) {
        bytes[index >> 3] |= 1 << 7 - (index & 7);
      }
    }
    return bytes;
  }
  function readText(reader, style, currentTextAlign, currentTextFontSize, d, budget) {
    const origin = readPoint(reader, d.width, d.height, d.xBits, d.yBits);
    const mask = reader.readBits(TEXT_MASK_BITS);
    const areaWidth = (mask & 1) !== 0 ? reader.readBits(d.xBits) + 1 : null;
    let align = currentTextAlign;
    if ((mask & 2) !== 0) {
      const raw = reader.readBits(TEXT_ALIGN_BITS);
      if (raw >= ALIGNS.length) {
        throw new McoImageV4InvalidPayloadError("Invalid MCOimg v4 text alignment");
      }
      align = ALIGNS[raw];
    }
    let fontSize = currentTextFontSize;
    if ((mask & 4) !== 0) {
      fontSize = reader.readBits(d.scalarBits) + 1;
    }
    const bitLength2 = reader.readCompactUint();
    const bits = readMcotxtBits(reader, bitLength2);
    let decoded;
    try {
      decoded = decodeMcotxtStream(bits, bitLength2);
    } catch (error) {
      if (error instanceof McotxtCodecError) {
        if (MCOTXT_UNSUPPORTED_CODES.has(error.code)) {
          throw new McoImageV4UnsupportedFormatError(`MCOtxt: ${error.message}`);
        }
        throw new McoImageV4InvalidPayloadError(`MCOtxt: ${error.message}`);
      }
      throw error;
    }
    let codePoints2 = 0;
    for (const _ of decoded.text) codePoints2++;
    budget.charge({ figures: 1, textCodePoints: codePoints2 });
    return { kind: "text", origin, width: areaWidth, fontSize, align, text: decoded.text, style };
  }

  // ../meshmonitor-src/src/utils/mcoImage/v4/validate.ts
  function validatePaletteRef(value, paletteLength, label) {
    if (value !== null && (value < 0 || value >= paletteLength)) {
      throw new McoImageV4InvalidPayloadError(`Invalid v4 ${label} palette index`);
    }
  }
  function validateStyle(style, paletteLength, scalarSize) {
    validatePaletteRef(style.fill, paletteLength, "fill");
    validatePaletteRef(style.stroke, paletteLength, "stroke");
    if (style.strokeWidth < 1 || style.strokeWidth > scalarSize) {
      throw new McoImageV4InvalidPayloadError("Invalid MCOimg v4 stroke width");
    }
  }
  function checkProfileColor(profile, color) {
    if (!isDynamicProfile(profile)) {
      if (color < 0 || color >= paletteSize(profile)) {
        throw new McoImageV4InvalidPayloadError(
          `Color ${color} is outside fixed profile PaletteProfile.${PaletteProfileName[profile]}`
        );
      }
      return;
    }
    if (!DynamicGlobalIndices[profile].includes(color)) {
      throw new McoImageV4InvalidPayloadError(
        `Color ${color} is outside dynamic profile PaletteProfile.${PaletteProfileName[profile]}`
      );
    }
  }
  var samePoint = (a, b) => a.x === b.x && a.y === b.y;
  function validateFigure(figure, canvasWidth, canvasHeight, profile, paletteLength) {
    const scalarSize = Math.max(canvasWidth, canvasHeight);
    if (figure.kind !== "raster") validateStyle(figure.style, paletteLength, scalarSize);
    const point = (value) => {
      if (!isCoordinateInRange(value.x, canvasWidth) || !isCoordinateInRange(value.y, canvasHeight)) {
        throw new McoImageV4InvalidPayloadError("MCOimg v4 point is outside the coordinate range");
      }
    };
    switch (figure.kind) {
      case "dot":
        point(figure.point);
        if (figure.style.stroke === null) {
          throw new McoImageV4InvalidPayloadError("MCOimg v4 dot requires a stroke color");
        }
        break;
      case "line":
        point(figure.start);
        point(figure.end);
        break;
      case "rect":
      case "ellipse":
        point(figure.first);
        point(figure.second);
        point(figure.third);
        if (samePoint(figure.first, figure.second) || samePoint(figure.first, figure.third) || samePoint(figure.second, figure.third)) {
          throw new McoImageV4InvalidPayloadError("MCOimg v4 area figure has duplicate control points");
        }
        break;
      case "path":
        if (figure.points.length < (figure.closed ? 3 : 2)) {
          throw new McoImageV4InvalidPayloadError("MCOimg v4 path has too few points");
        }
        for (const value of figure.points) point(value);
        break;
      case "wave":
        point(figure.start);
        point(figure.end);
        if (figure.depth === 0 || Math.abs(figure.depth) > scalarSize) {
          throw new McoImageV4InvalidPayloadError("Invalid MCOimg v4 wave depth");
        }
        break;
      case "text":
        point(figure.origin);
        if (figure.width !== null && (figure.width < 1 || figure.width > canvasWidth)) {
          throw new McoImageV4InvalidPayloadError("Invalid MCOimg v4 text area width");
        }
        if (figure.fontSize < 1 || figure.fontSize > scalarSize) {
          throw new McoImageV4InvalidPayloadError("Invalid MCOimg v4 text font size");
        }
        break;
      case "raster":
        point({ x: figure.x, y: figure.y });
        if (figure.width < 1 || figure.width > 256 || figure.height < 1 || figure.height > 256) {
          throw new McoImageV4InvalidPayloadError("Invalid MCOimg v4 raster layer size");
        }
        if (figure.pixels.length !== figure.width * figure.height) {
          throw new McoImageV4InvalidPayloadError("Invalid MCOimg v4 raster layer pixels");
        }
        if (figure.transparentColor !== null) checkProfileColor(profile, figure.transparentColor);
        break;
      case "group":
        if (figure.figures.length === 0) {
          throw new McoImageV4InvalidPayloadError("MCOimg v4 group is empty");
        }
        for (const child of figure.figures) {
          if (child.kind === "raster") {
            throw new McoImageV4InvalidPayloadError("MCOimg v4 raster layer cannot be nested in a group");
          }
          validateFigure(child, canvasWidth, canvasHeight, profile, paletteLength);
        }
        break;
    }
  }

  // ../meshmonitor-src/src/utils/mcoImage/v4/decoder.ts
  var withFill = (style, fill) => ({ ...style, fill });
  var withStroke = (style, stroke) => ({ ...style, stroke });
  var withStrokeWidth = (style, strokeWidth) => ({ ...style, strokeWidth });
  function chargeCopies(budget, source, count) {
    const w = figureWeight(source);
    budget.charge({
      figures: w.figures * count,
      points: w.points * count,
      textCodePoints: w.textCodePoints * count
    });
  }
  function repeatOf(budget, source, dx, dy, style) {
    chargeCopies(budget, source, 1);
    return withStyle(translated(source, dx, dy), style);
  }
  function decodeV4Body(body, limits = MCO_V4_DEFAULT_LIMITS) {
    try {
      if (body.length === 0) {
        throw new McoImageV4InvalidPayloadError("MCOimg v4 payload too short");
      }
      const nonce = body[0];
      const decoded = decodeCanonicalDocumentPrefix(body.subarray(1), new V4DecodeBudget(limits));
      const { document: document2, canonicalDocument } = decoded;
      const reader = new V4ByteReader(body.subarray(1 + canonicalDocument.length));
      let targetName = null;
      let replyTimestamp = null;
      if (reader.remaining > 0) {
        const flags = reader.readByte();
        if ((flags & ~3) !== 0) {
          throw new McoImageV4InvalidPayloadError("Unknown v4 transport flags");
        }
        if ((flags & 1) !== 0) {
          const length = reader.readCanonicalVarUint7();
          if (length <= 0) {
            throw new McoImageV4InvalidPayloadError("Empty v4 target name");
          }
          targetName = new TextDecoder("utf-8", { fatal: true }).decode(reader.readBytes(length));
        }
        if ((flags & 2) !== 0) {
          replyTimestamp = reader.readUint32Le();
        }
        if (reader.remaining !== 0) {
          throw new McoImageV4InvalidPayloadError("Trailing v4 transport bytes");
        }
      }
      return { document: document2, canonicalDocument, nonce, targetName, replyTimestamp };
    } catch (error) {
      if (error instanceof McoImageV4CodecError) throw error;
      if (error instanceof McoImageV3CodecError || error instanceof McotxtCodecError) {
        throw new McoImageV4InvalidPayloadError(error.message);
      }
      throw new McoImageV4InvalidPayloadError(`Invalid v4 payload: ${error instanceof Error ? error.message : String(error)}`);
    }
  }
  function decodeV4Text(text, limits = MCO_V4_DEFAULT_LIMITS) {
    const trimmed = text.trimStart();
    if (!trimmed.startsWith(TEXT_PREFIX_V4)) {
      throw new McoImageV4InvalidPayloadError("Not an MCOimg v4 text");
    }
    let body;
    try {
      body = base91Decode(trimmed.substring(TEXT_PREFIX_V4.length));
    } catch (error) {
      if (error instanceof McoImageV3CodecError) {
        throw new McoImageV4InvalidPayloadError("Invalid MCOimg v4 Base91 character");
      }
      throw error;
    }
    return decodeV4Body(body, limits);
  }
  function decodeCanonicalDocumentPrefix(bytes, budget) {
    const reader = new V4BitReader(bytes);
    const document2 = readCanonicalDocument(reader, budget);
    reader.finishByte();
    return { document: document2, canonicalDocument: bytes.subarray(0, reader.byteOffset) };
  }
  function containsRasterLayer(figures) {
    for (const figure of figures) {
      if (figure.kind === "raster") return true;
      if (figure.kind === "group" && containsRasterLayer(figure.figures)) return true;
    }
    return false;
  }
  function readCanonicalDocument(reader, budget) {
    var _a, _b;
    const modeIndex = reader.readBits(MODE_BITS);
    if (modeIndex !== Mode.vector && modeIndex !== Mode.mixed) {
      throw new McoImageV4UnsupportedFormatError("Unsupported MCOimg v4 mode");
    }
    const mode = modeIndex === Mode.vector ? "vector" : "mixed";
    const profileIndex = reader.readBits(4);
    if (profileIndex >= PaletteProfileName.length) {
      throw new McoImageV4InvalidPayloadError("Invalid v4 palette profile");
    }
    const paletteProfile = profileFromId(profileIndex);
    const { width, height } = readDimensions2(reader);
    const colorBits = profileColorBits(paletteProfile);
    const palette = [];
    const paletteIndexByColor = /* @__PURE__ */ new Map();
    const localColorFromProfileColor = (color) => {
      const existing = paletteIndexByColor.get(color);
      if (existing !== void 0) return existing;
      const index = palette.length;
      palette.push(color);
      paletteIndexByColor.set(color, index);
      return index;
    };
    const localColorFromProfileRef = () => {
      const ref = reader.readBits(colorBits);
      return localColorFromProfileColor(colorFromProfileRef2(paletteProfile, ref));
    };
    const optionalLocalColorFromProfileRef = () => reader.readBit() ? localColorFromProfileRef() : null;
    const xBits = coordinateBits(width);
    const yBits = coordinateBits(height);
    const dims = { width, height, xBits, yBits, scalarBits: scalarBits(width, height) };
    const defaultBackground = localColorFromProfileColor(whiteIndexFor(paletteProfile));
    const background = reader.readBit() ? optionalLocalColorFromProfileRef() : defaultBackground;
    let currentStyle = {
      fill: null,
      stroke: localColorFromProfileColor(blackIndexFor(paletteProfile)),
      strokeWidth: 1
    };
    const initialStyle = currentStyle;
    let currentTextAlign = "left";
    let currentTextFontSize = textDefaultFontSize(width);
    const figures = [];
    const history = [];
    const ctx = { reader, dims, profile: paletteProfile, budget, optionalColor: optionalLocalColorFromProfileRef };
    const addFigure = (figure) => {
      validateFigure(figure, width, height, paletteProfile, palette.length);
      figures.push(figure);
      if (figure.kind !== "raster") history.push(figure);
    };
    for (; ; ) {
      const opcode = reader.readBits(OP_BITS);
      if (opcode === OP_END) break;
      switch (opcode) {
        case OP_SET_FILL:
          currentStyle = withFill(currentStyle, optionalLocalColorFromProfileRef());
          break;
        case OP_SET_STROKE:
          currentStyle = withStroke(currentStyle, optionalLocalColorFromProfileRef());
          break;
        case OP_SET_STROKE_WIDTH:
          currentStyle = withStrokeWidth(currentStyle, reader.readBits(dims.scalarBits) + 1);
          break;
        case OP_REPEAT_LAST: {
          if (history.length === 0) {
            throw new McoImageV4InvalidPayloadError("MCOimg v4 repeat has no previous figure");
          }
          const dx = zigZagDecode(reader.readBits(xBits + 1));
          const dy = zigZagDecode(reader.readBits(yBits + 1));
          addFigure(repeatOf(budget, history[history.length - 1], dx, dy, currentStyle));
          break;
        }
        case OP_REPEAT_SHORT: {
          if (history.length === 0) {
            throw new McoImageV4InvalidPayloadError("MCOimg v4 repeat has no previous figure");
          }
          const shortBits = DELTA_WIDTHS[reader.readBits(2)];
          const dx = zigZagDecode(reader.readBits(shortBits));
          const dy = zigZagDecode(reader.readBits(shortBits));
          addFigure(repeatOf(budget, history[history.length - 1], dx, dy, currentStyle));
          break;
        }
        case OP_EXTENDED: {
          const result = readExtendedCommand(ctx, currentStyle, history, mode === "mixed", currentTextAlign, currentTextFontSize);
          currentStyle = result.style;
          currentTextAlign = (_a = result.textAlign) != null ? _a : currentTextAlign;
          currentTextFontSize = (_b = result.textFontSize) != null ? _b : currentTextFontSize;
          for (const figure of result.figures) addFigure(figure);
          break;
        }
        default:
          addFigure(readFigure(opcode, ctx, currentStyle));
      }
    }
    if (mode === "mixed" && !containsRasterLayer(figures)) {
      throw new McoImageV4InvalidPayloadError("MCOimg v4 mixed document has no raster layers");
    }
    return { mode, width, height, paletteProfile, palette, background, initialStyle, figures };
  }
  function readFigure(opcode, ctx, style) {
    const { reader, dims: d, budget } = ctx;
    const point = () => readPoint(reader, d.width, d.height, d.xBits, d.yBits);
    switch (opcode) {
      case OP_DOT: {
        const figure = { kind: "dot", point: point(), style };
        budget.charge({ figures: 1, points: 1 });
        return figure;
      }
      case OP_LINE: {
        const start = point();
        const end = point();
        budget.charge({ figures: 1 });
        return { kind: "line", start, end, style };
      }
      case OP_RECT:
      case OP_ELLIPSE: {
        const first = point();
        const second = point();
        const third = point();
        budget.charge({ figures: 1 });
        return { kind: opcode === OP_RECT ? "rect" : "ellipse", first, second, third, style };
      }
      case OP_RECT_AXIS_ALIGNED:
      case OP_ELLIPSE_AXIS_ALIGNED: {
        const swapped = reader.readBit();
        const first = point();
        const second = point();
        const third = swapped ? { x: second.x, y: first.y } : { x: first.x, y: second.y };
        budget.charge({ figures: 1 });
        return { kind: opcode === OP_RECT_AXIS_ALIGNED ? "rect" : "ellipse", first, second, third, style };
      }
      case OP_PATH_ABSOLUTE:
      case OP_PATH_DELTA: {
        const path = readPath(opcode, reader, style, d, budget);
        budget.charge({ figures: 1 });
        return path;
      }
      case OP_WAVE: {
        const closed = reader.readBit();
        const start = point();
        const end = point();
        const negative = reader.readBit();
        const magnitude = reader.readBits(d.scalarBits) + 1;
        budget.charge({ figures: 1 });
        return { kind: "wave", start, end, depth: negative ? -magnitude : magnitude, closed, style };
      }
      default:
        throw new McoImageV4InvalidPayloadError(`Unknown MCOimg v4 opcode: ${opcode}`);
    }
  }
  function readRepeatDelta(ctx, short) {
    const { reader, dims: d } = ctx;
    if (short) {
      const shortBits = DELTA_WIDTHS[reader.readBits(2)];
      const dx2 = zigZagDecode(reader.readBits(shortBits));
      const dy2 = zigZagDecode(reader.readBits(shortBits));
      return { dx: dx2, dy: dy2 };
    }
    const dx = zigZagDecode(reader.readBits(d.xBits + 1));
    const dy = zigZagDecode(reader.readBits(d.yBits + 1));
    return { dx, dy };
  }
  function readExtendedCommand(ctx, style, history, allowRasterLayer, textAlign, textFontSize) {
    const { reader, dims: d, budget } = ctx;
    const one = (figure) => ({ style, figures: [figure] });
    const point = () => readPoint(reader, d.width, d.height, d.xBits, d.yBits);
    const subop = reader.readBits(EXT_BITS);
    switch (subop) {
      case EXT_SET_STYLE: {
        const mask = reader.readBits(3);
        if (mask === 0) {
          throw new McoImageV4InvalidPayloadError("Empty MCOimg v4 style change");
        }
        let next = style;
        if ((mask & 1) !== 0) next = withFill(next, ctx.optionalColor());
        if ((mask & 2) !== 0) next = withStroke(next, ctx.optionalColor());
        if ((mask & 4) !== 0) next = withStrokeWidth(next, reader.readBits(d.scalarBits) + 1);
        return { style: next, figures: [] };
      }
      case EXT_LINE_DELTA: {
        const points = readPointDeltaSequence(reader, 2, d);
        budget.charge({ figures: 1 });
        return one({ kind: "line", start: points[0], end: points[1], style });
      }
      case EXT_LINE_AXIS_DELTA: {
        const vertical = reader.readBit();
        const shortBits = DELTA_WIDTHS[reader.readBits(2)];
        const start = point();
        const delta = zigZagDecode(reader.readBits(shortBits));
        const end = vertical ? { x: start.x, y: start.y + delta } : { x: start.x + delta, y: start.y };
        validatePointInPayload(end, d.width, d.height);
        budget.charge({ figures: 1 });
        return one({ kind: "line", start, end, style });
      }
      case EXT_LINE_AXIS_ABSOLUTE: {
        const vertical = reader.readBit();
        budget.charge({ figures: 1 });
        if (vertical) {
          const x = readCoordinate(reader, d.xBits, d.width);
          const startY = readCoordinate(reader, d.yBits, d.height);
          const endY = readCoordinate(reader, d.yBits, d.height);
          return one({ kind: "line", start: { x, y: startY }, end: { x, y: endY }, style });
        }
        const y = readCoordinate(reader, d.yBits, d.height);
        const startX = readCoordinate(reader, d.xBits, d.width);
        const endX = readCoordinate(reader, d.xBits, d.width);
        return one({ kind: "line", start: { x: startX, y }, end: { x: endX, y }, style });
      }
      case EXT_AREA_DELTA: {
        const isEllipse = reader.readBit();
        const points = readPointDeltaSequence(reader, 3, d);
        budget.charge({ figures: 1 });
        return one({
          kind: isEllipse ? "ellipse" : "rect",
          first: points[0],
          second: points[1],
          third: points[2],
          style
        });
      }
      case EXT_WAVE_DELTA: {
        const closed = reader.readBit();
        const negative = reader.readBit();
        const magnitude = reader.readBits(d.scalarBits) + 1;
        const points = readPointDeltaSequence(reader, 2, d);
        budget.charge({ figures: 1 });
        return one({
          kind: "wave",
          start: points[0],
          end: points[1],
          depth: negative ? -magnitude : magnitude,
          closed,
          style
        });
      }
      case EXT_ELLIPSE_DEPTH: {
        const first = point();
        const second = point();
        const negative = reader.readBit();
        const magnitude = reader.readBits(d.scalarBits) + 1;
        const third = ellipseThirdFromDepth(first, second, negative ? -magnitude : magnitude);
        if (third === null) {
          throw new McoImageV4InvalidPayloadError("Invalid MCOimg v4 ellipse depth");
        }
        budget.charge({ figures: 1 });
        return one({ kind: "ellipse", first, second, third, style });
      }
      case EXT_REPEAT_BACK: {
        const distance = reader.readBits(3) + 1;
        if (distance < 2 || distance > history.length) {
          throw new McoImageV4InvalidPayloadError("MCOimg v4 repeat back has no matching figure");
        }
        const short = reader.readBit();
        const { dx, dy } = readRepeatDelta(ctx, short);
        return one(repeatOf(budget, history[history.length - distance], dx, dy, style));
      }
      case EXT_REPEAT_COLOR_RUN: {
        if (history.length === 0) {
          throw new McoImageV4InvalidPayloadError("MCOimg v4 repeat color run has no previous figure");
        }
        const strokeColorRun = reader.readBit();
        const short = reader.readBit();
        const { dx, dy } = readRepeatDelta(ctx, short);
        const count = reader.readCompactUint() + 2;
        const hasColorChanges = reader.readBit();
        let previous = history[history.length - 1];
        chargeCopies(budget, previous, count);
        const out = [];
        let currentRunStyle = style;
        for (let index = 0; index < count; index++) {
          if (index > 0 && hasColorChanges) {
            const color = ctx.optionalColor();
            currentRunStyle = strokeColorRun ? withStroke(style, color) : withFill(style, color);
          }
          const figure = withStyle(translated(previous, dx, dy), currentRunStyle);
          out.push(figure);
          previous = figure;
        }
        return { style: currentRunStyle, figures: out };
      }
      case EXT_DOT_RUN:
        return { style, figures: readDotRun(reader, style, d, budget) };
      case EXT_PATH_ORTHOGONAL: {
        const path = readOrthogonalPath(reader, style, d, budget);
        budget.charge({ figures: 1 });
        return one(path);
      }
      case EXT_PATH_BOUNDS: {
        const path = readBoundsPath(reader, style, d, budget);
        budget.charge({ figures: 1 });
        return one(path);
      }
      case EXT_PATH_BOUNDS_DELTA: {
        const path = readBoundsDeltaPath(reader, style, d, budget);
        budget.charge({ figures: 1 });
        return one(path);
      }
      case EXT_ESCAPE: {
        const extended = reader.readBits(EXT2_BITS);
        if (extended !== EXT2_TEXT) {
          throw new McoImageV4UnsupportedFormatError(`Unknown MCOimg v4 extended command: ${extended}`);
        }
        const textFigure = readText(reader, style, textAlign, textFontSize, d, budget);
        return { style, textAlign: textFigure.align, textFontSize: textFigure.fontSize, figures: [textFigure] };
      }
      case EXT_RASTER_LAYER:
        if (!allowRasterLayer) {
          throw new McoImageV4InvalidPayloadError("MCOimg v4 raster layer is only valid in mixed mode");
        }
        return one(readRasterLayer(reader, ctx.profile, d, budget));
      case EXT_GROUP:
        return readGroup(ctx, style, textAlign, textFontSize);
      default:
        throw new McoImageV4UnsupportedFormatError(`Unknown MCOimg v4 extended opcode: ${subop}`);
    }
  }
  function readGroup(ctx, style, textAlign, textFontSize) {
    var _a, _b;
    const { reader, dims: d, budget } = ctx;
    const count = reader.readCompactUint() + 1;
    let nestedStyle = style;
    let nestedTextAlign = textAlign;
    let nestedTextFontSize = textFontSize;
    const nestedHistory = [];
    const figures = [];
    const addNestedFigures = (next) => {
      if (figures.length + next.length > count) {
        throw new McoImageV4InvalidPayloadError("MCOimg v4 group contains too many figures");
      }
      for (const figure of next) {
        figures.push(figure);
        nestedHistory.push(figure);
      }
    };
    budget.enterGroup();
    while (figures.length < count) {
      const nestedOpcode = reader.readBits(OP_BITS);
      switch (nestedOpcode) {
        case OP_END:
          throw new McoImageV4InvalidPayloadError("Unexpected MCOimg v4 end inside group");
        case OP_SET_FILL:
          nestedStyle = withFill(nestedStyle, ctx.optionalColor());
          break;
        case OP_SET_STROKE:
          nestedStyle = withStroke(nestedStyle, ctx.optionalColor());
          break;
        case OP_SET_STROKE_WIDTH:
          nestedStyle = withStrokeWidth(nestedStyle, reader.readBits(d.scalarBits) + 1);
          break;
        case OP_REPEAT_LAST: {
          if (nestedHistory.length === 0) {
            throw new McoImageV4InvalidPayloadError("MCOimg v4 group repeat has no previous figure");
          }
          const dx = zigZagDecode(reader.readBits(d.xBits + 1));
          const dy = zigZagDecode(reader.readBits(d.yBits + 1));
          addNestedFigures([repeatOf(budget, nestedHistory[nestedHistory.length - 1], dx, dy, nestedStyle)]);
          break;
        }
        case OP_REPEAT_SHORT: {
          if (nestedHistory.length === 0) {
            throw new McoImageV4InvalidPayloadError("MCOimg v4 group repeat has no previous figure");
          }
          const shortBits = DELTA_WIDTHS[reader.readBits(2)];
          const dx = zigZagDecode(reader.readBits(shortBits));
          const dy = zigZagDecode(reader.readBits(shortBits));
          addNestedFigures([repeatOf(budget, nestedHistory[nestedHistory.length - 1], dx, dy, nestedStyle)]);
          break;
        }
        case OP_EXTENDED: {
          const result = readExtendedCommand(ctx, nestedStyle, nestedHistory, false, nestedTextAlign, nestedTextFontSize);
          nestedStyle = result.style;
          nestedTextAlign = (_a = result.textAlign) != null ? _a : nestedTextAlign;
          nestedTextFontSize = (_b = result.textFontSize) != null ? _b : nestedTextFontSize;
          addNestedFigures(result.figures);
          break;
        }
        default:
          addNestedFigures([readFigure(nestedOpcode, ctx, nestedStyle)]);
      }
    }
    budget.leaveGroup();
    budget.charge({ figures: 1 });
    return { style, figures: [{ kind: "group", figures, style }] };
  }

  // ../meshmonitor-src/src/utils/mcoImage/v4/captions.ts
  function collect(figures, out) {
    for (const figure of figures) {
      if (figure.kind === "group") {
        collect(figure.figures, out);
      } else if (figure.kind === "text") {
        const text = figure.text.replace(/\n/g, " ").trim();
        if (text !== "" && out[out.length - 1] !== text) out.push(text);
      }
    }
  }
  function collectV4Captions(doc) {
    const out = [];
    collect(doc.figures, out);
    return out;
  }

  // ../meshmonitor-src/src/utils/mcoImage/v4/textLayout.ts
  var V4_TEXT_CAP_HEIGHT_EM = 0.727;
  var V4_TEXT_DESCENT_EM = 0.241;
  function lineBoxCells(fontSize) {
    return Math.ceil(fontSize * (V4_TEXT_CAP_HEIGHT_EM + 2 * V4_TEXT_DESCENT_EM));
  }
  function breakWord(word, areaWidth, measure) {
    const chunks = [];
    let cur = "";
    for (const ch of word) {
      if (cur !== "" && measure(cur + ch) > areaWidth) {
        chunks.push(cur);
        cur = ch;
      } else {
        cur += ch;
      }
    }
    chunks.push(cur);
    return chunks;
  }
  function wrapParagraph(paragraph, areaWidth, measure) {
    var _a;
    const lines = [];
    let cur = "";
    for (const word of paragraph.split(" ")) {
      const candidate = cur === "" ? word : `${cur} ${word}`;
      if (measure(candidate) <= areaWidth) {
        cur = candidate;
        continue;
      }
      if (cur !== "") lines.push(cur);
      if (measure(word) <= areaWidth) {
        cur = word;
      } else {
        const chunks = breakWord(word, areaWidth, measure);
        cur = (_a = chunks.pop()) != null ? _a : "";
        lines.push(...chunks);
      }
    }
    lines.push(cur);
    return lines;
  }
  function layoutV4Text(text, areaWidth, align, measure) {
    const out = [];
    for (const paragraph of text.split("\n")) {
      for (const raw of wrapParagraph(paragraph, areaWidth, measure)) {
        const line = raw.replace(/ +$/, "");
        const width = line === "" ? 0 : measure(line);
        const free = areaWidth - width;
        const x = align === "center" ? free / 2 : align === "right" ? free : 0;
        out.push({ text: line, width, x });
      }
    }
    return out;
  }

  // ../meshmonitor-src/src/utils/mcoImage/v4/paint.ts
  var TWO_PI = Math.PI * 2;
  var cell = (p) => ({ x: p.x + 0.5, y: p.y + 0.5 });
  function hex(view, localIndex) {
    const rgb = paletteRgb(view.doc.paletteProfile, view.doc.palette[localIndex]);
    return `#${rgb.toString(16).padStart(6, "0")}`;
  }
  function defaultLayerSource(rgba, w, h) {
    if (typeof document === "undefined") return null;
    const canvas = document.createElement("canvas");
    canvas.width = w;
    canvas.height = h;
    const c = canvas.getContext("2d");
    if (!c) return null;
    const data = c.createImageData(w, h);
    data.data.set(rgba);
    c.putImageData(data, 0, 0);
    return canvas;
  }
  function drawPath(view, build, style, closedStroke) {
    const { ctx } = view;
    if (style.fill !== null) {
      ctx.beginPath();
      build();
      ctx.closePath();
      ctx.fillStyle = hex(view, style.fill);
      ctx.fill("nonzero");
    }
    if (style.stroke !== null) {
      ctx.beginPath();
      build();
      if (closedStroke) ctx.closePath();
      ctx.strokeStyle = hex(view, style.stroke);
      ctx.lineWidth = style.strokeWidth;
      ctx.stroke();
    }
  }
  function polyline(view, pts) {
    return () => {
      pts.forEach((p, i) => i === 0 ? view.ctx.moveTo(p.x, p.y) : view.ctx.lineTo(p.x, p.y));
    };
  }
  function drawEllipse(view, first, second, third, style) {
    const a = cell(first);
    const b = cell(second);
    const c = cell(third);
    const dx = b.x - a.x;
    const dy = b.y - a.y;
    const length = Math.sqrt(dx * dx + dy * dy);
    if (length === 0) return;
    const cx = (a.x + b.x) / 2;
    const cy = (a.y + b.y) / 2;
    const semiMinor = Math.abs((c.x - cx) * (-dy / length) + (c.y - cy) * (dx / length));
    if (semiMinor < 0.5) {
      drawPath(view, polyline(view, [a, b]), style, false);
      return;
    }
    const semiMajor = length / 2;
    const angle = Math.atan2(dy, dx);
    drawPath(view, () => view.ctx.ellipse(cx, cy, semiMajor, semiMinor, angle, 0, TWO_PI), style, true);
  }
  function drawText(view, figure) {
    var _a;
    const { ctx, doc, scale, offsetX, offsetY } = view;
    const { fill, stroke } = figure.style;
    if (stroke === null && fill === null) return;
    const origin = cell(figure.origin);
    const areaWidth = (_a = figure.width) != null ? _a : Math.max(1, Math.min(doc.width, doc.width - figure.origin.x));
    const lineBox = lineBoxCells(figure.fontSize);
    ctx.save();
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.font = `${figure.fontSize * scale}px ${view.opts.fontFamily}`;
    ctx.textBaseline = "alphabetic";
    ctx.textAlign = "left";
    const lines = layoutV4Text(figure.text, areaWidth, figure.align, (s) => ctx.measureText(s).width / scale);
    if (fill !== null) {
      ctx.fillStyle = hex(view, fill);
      ctx.fillRect(
        offsetX + origin.x * scale,
        offsetY + origin.y * scale,
        areaWidth * scale,
        lines.length * lineBox * scale
      );
    }
    if (stroke !== null) {
      const ascent = ctx.measureText("H").actualBoundingBoxAscent;
      const capCells = Number.isFinite(ascent) ? ascent / scale : V4_TEXT_CAP_HEIGHT_EM * figure.fontSize;
      ctx.fillStyle = hex(view, stroke);
      lines.forEach((line, i) => {
        if (line.text === "") return;
        const baseline = origin.y + i * lineBox + (lineBox + capCells) / 2;
        ctx.fillText(line.text, offsetX + (origin.x + line.x) * scale, offsetY + baseline * scale);
      });
    }
    ctx.restore();
  }
  function drawFigure(view, figure) {
    var _a;
    const { ctx } = view;
    switch (figure.kind) {
      case "dot": {
        if (figure.style.stroke === null) return;
        const p = cell(figure.point);
        ctx.beginPath();
        ctx.arc(p.x, p.y, figure.style.strokeWidth / 2, 0, TWO_PI);
        ctx.fillStyle = hex(view, figure.style.stroke);
        ctx.fill("nonzero");
        return;
      }
      case "line": {
        if (figure.style.stroke === null) return;
        const a = cell(figure.start);
        const b = cell(figure.end);
        ctx.beginPath();
        ctx.moveTo(a.x, a.y);
        ctx.lineTo(b.x, b.y);
        ctx.strokeStyle = hex(view, figure.style.stroke);
        ctx.lineWidth = figure.style.strokeWidth;
        ctx.stroke();
        return;
      }
      case "rect": {
        const a = cell(figure.first);
        const b = cell(figure.third);
        const c = cell(figure.second);
        const d = { x: a.x + c.x - b.x, y: a.y + c.y - b.y };
        drawPath(view, polyline(view, [a, b, c, d]), figure.style, true);
        return;
      }
      case "ellipse":
        drawEllipse(view, figure.first, figure.second, figure.third, figure.style);
        return;
      case "path":
        drawPath(view, polyline(view, figure.points.map(cell)), figure.style, figure.closed);
        return;
      case "wave": {
        const a = cell(figure.start);
        const b = cell(figure.end);
        const dx = b.x - a.x;
        const dy = b.y - a.y;
        const length = Math.sqrt(dx * dx + dy * dy);
        if (length === 0) return;
        const cx = (a.x + b.x) / 2 + -dy / length * figure.depth * 2;
        const cy = (a.y + b.y) / 2 + dx / length * figure.depth * 2;
        drawPath(
          view,
          () => {
            ctx.moveTo(a.x, a.y);
            ctx.quadraticCurveTo(cx, cy, b.x, b.y);
          },
          figure.style,
          figure.closed
        );
        return;
      }
      case "text":
        drawText(view, figure);
        return;
      case "raster": {
        const make = (_a = view.opts.createLayerSource) != null ? _a : defaultLayerSource;
        const source = make(figure.rgba, figure.width, figure.height);
        if (!source) return;
        ctx.save();
        ctx.imageSmoothingEnabled = false;
        ctx.drawImage(source, figure.x, figure.y, figure.width, figure.height);
        ctx.restore();
        return;
      }
      case "group":
        for (const child of figure.figures) drawFigure(view, child);
    }
  }
  function paintMcoImageV4(ctx, doc, opts) {
    const scale = Math.min(opts.pixelWidth / doc.width, opts.pixelHeight / doc.height);
    const offsetX = (opts.pixelWidth - doc.width * scale) / 2;
    const offsetY = (opts.pixelHeight - doc.height * scale) / 2;
    const view = { ctx, doc, opts, scale, offsetX, offsetY };
    ctx.save();
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.clearRect(0, 0, opts.pixelWidth, opts.pixelHeight);
    ctx.translate(offsetX, offsetY);
    ctx.scale(scale, scale);
    ctx.beginPath();
    ctx.rect(0, 0, doc.width, doc.height);
    ctx.clip();
    ctx.lineCap = "square";
    ctx.lineJoin = "miter";
    if (doc.background !== null) {
      ctx.fillStyle = hex(view, doc.background);
      ctx.fillRect(0, 0, doc.width, doc.height);
    }
    for (const figure of doc.figures) drawFigure(view, figure);
    ctx.restore();
  }

  // ../meshmonitor-src/src/utils/mcoImage/v4/dump.ts
  var pt = (p) => ({ x: p.x, y: p.y });
  function st(s, pal) {
    return {
      fill: s.fill === null ? null : pal[s.fill],
      stroke: s.stroke === null ? null : pal[s.stroke],
      strokeWidth: s.strokeWidth
    };
  }
  function fig(f, pal, canvasWidth) {
    var _a;
    switch (f.kind) {
      case "dot":
        return { kind: "dot", point: pt(f.point), style: st(f.style, pal) };
      case "line":
        return { kind: "line", start: pt(f.start), end: pt(f.end), style: st(f.style, pal) };
      case "rect":
      case "ellipse":
        return { kind: f.kind, first: pt(f.first), second: pt(f.second), third: pt(f.third), style: st(f.style, pal) };
      case "path":
        return { kind: "path", closed: f.closed, points: f.points.map(pt), style: st(f.style, pal) };
      case "wave":
        return { kind: "wave", start: pt(f.start), end: pt(f.end), depth: f.depth, closed: f.closed, style: st(f.style, pal) };
      case "text":
        return {
          kind: "text",
          origin: pt(f.origin),
          width: f.width,
          resolvedWidth: (_a = f.width) != null ? _a : textDefaultWidth(canvasWidth, f.origin.x),
          fontSize: f.fontSize,
          align: f.align,
          text: f.text,
          style: st(f.style, pal)
        };
      case "raster":
        return {
          kind: "raster",
          x: f.x,
          y: f.y,
          width: f.width,
          height: f.height,
          transparentColor: f.transparentColor,
          pixels: [...f.pixels]
        };
      case "group":
        return { kind: "group", style: st(f.style, pal), figures: f.figures.map((c) => fig(c, pal, canvasWidth)) };
    }
  }
  var hex2 = (bytes) => Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
  function dumpV4(decoded) {
    const doc = decoded.document;
    return {
      mode: doc.mode,
      width: doc.width,
      height: doc.height,
      paletteProfile: PaletteProfileName[doc.paletteProfile],
      palette: [...doc.palette],
      background: doc.background === null ? null : doc.palette[doc.background],
      nonce: decoded.nonce,
      targetName: decoded.targetName,
      replyTimestamp: decoded.replyTimestamp,
      canonicalDocumentHex: hex2(decoded.canonicalDocument),
      figures: doc.figures.map((f) => fig(f, doc.palette, doc.width))
    };
  }
  return __toCommonJS(entry_exports);
})();
