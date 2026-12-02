import * as Effect from "effect/Effect";

import * as Schema from "effect/Schema";

import * as SchemaGetter from "effect/SchemaGetter";

import * as SchemaTransformation from "effect/SchemaTransformation";

// Hermes copies the string on every `trim()`, even when nothing changes.
// Returning the original keeps repeated IDs shared after decode.
const trim = (value: string) => {
  const trimmed = value.trim();
  return trimmed.length === value.length ? value : trimmed;
};

export const TrimmedString = Schema.String.pipe(
  Schema.decodeTo(
    Schema.String,
    SchemaTransformation.transformEffect({
      decode: (value) => Effect.succeed(trim(value)),
      encode: (value) => Effect.succeed(trim(value)),
    }),
  ),
);

// `make` and encode see untrimmed values; `isNonEmpty` would accept whitespace that encodes to an invalid empty string.
const isNonBlank = Schema.makeFilter((value: string) => value.trim().length > 0, {
  expected: "a non-blank string",
  toJsonSchema: () => [{ minLength: 1 }, true],
  arbitraryConstraint: { minLength: 1 },
});

export const TrimmedNonEmptyString = TrimmedString.check(isNonBlank);

// Git forbids ASCII space and control characters in ref names but allows Unicode whitespace such
// as U+00A0 and U+3000, which `String.prototype.trim` would strip from a name's edges.
export function trimAsciiWhitespace(value: string): string {
  let start = 0;
  let end = value.length;
  while (start < end && isAsciiWhitespace(value.charCodeAt(start))) start++;
  while (end > start && isAsciiWhitespace(value.charCodeAt(end - 1))) end--;
  return end - start === value.length ? value : value.slice(start, end);
}

function isAsciiWhitespace(code: number): boolean {
  return code === 0x20 || (code >= 0x09 && code <= 0x0d);
}

const isNonBlankGitRefName = Schema.makeFilter(
  (value: string) => trimAsciiWhitespace(value).length > 0,
  {
    expected: "a non-blank string",
    toJsonSchema: () => [{ minLength: 1 }, true],
    arbitraryConstraint: { minLength: 1 },
  },
);

/** A branch, ref or remote name. Unlike `TrimmedNonEmptyString`, it keeps Unicode whitespace. */
export const GitRefName = Schema.String.pipe(
  Schema.decodeTo(
    Schema.String,
    SchemaTransformation.transformEffect({
      decode: (value) => Effect.succeed(trimAsciiWhitespace(value)),
      encode: (value) => Effect.succeed(trimAsciiWhitespace(value)),
    }),
  ),
).check(isNonBlankGitRefName);

export const NonNegativeInt = Schema.Int.check(Schema.isGreaterThanOrEqualTo(0));

export const PositiveInt = Schema.Int.check(Schema.isGreaterThanOrEqualTo(1));

export const IsoDateTime = Schema.String;

export type IsoDateTime = typeof IsoDateTime.Type;

const UnknownArrayElement = Schema.Unknown.pipe(
  Schema.decodeTo(Schema.Undefined, {
    decode: SchemaGetter.succeed(undefined),
    encode: SchemaGetter.passthrough(),
  }),
);

/** Prefer {@link ForwardCompatibleUnion} for tagged unions so malformed known members still fail. */
export const ForwardCompatibleArray = <Element extends Schema.Top>(element: Element) =>
  // Exit derives its wire codec from the encoded shape, which keeps the union but drops recovery middleware.
  Schema.Array(
    Schema.Union([element, UnknownArrayElement]).pipe(
      Schema.catchEncoding(() => Effect.succeedSome(undefined)),
    ),
  ).pipe(
    Schema.decodeTo(
      Schema.Array(
        Schema.UndefinedOr(Schema.toType(element)).pipe(
          Schema.catchEncoding(() => Effect.succeedSome(undefined)),
        ),
      ).check(
        // Schema.is/make must reject holes; abort before later array checks.
        Schema.makeFilter(
          (values) => {
            // Every index, not `every`, which skips the holes of a sparse array.
            for (let index = 0; index < values.length; index++) {
              if (values[index] === undefined) return false;
            }
            return true;
          },
          { expected: "an array without holes" },
          true,
        ),
      ),
      SchemaTransformation.transform<
        ReadonlyArray<Element["Type"]>,
        ReadonlyArray<Element["Type"] | undefined>
      >({
        decode: (values) => values.filter((value) => value !== undefined),
        encode: (values) => values.filter((value) => value !== undefined),
      }),
    ),
  ) as unknown as ForwardCompatibleArray<Element>;

export type ForwardCompatibleArray<Element extends Schema.Top> = Schema.Codec<
  ReadonlyArray<Element["Type"]>,
  ReadonlyArray<Element["Encoded"]>,
  Element["DecodingServices"],
  Element["EncodingServices"]
>;

const makeEntityId = <Brand extends string>(brand: Parameters<typeof Schema.brand<Brand>>[0]) => {
  return TrimmedNonEmptyString.pipe(Schema.brand<Brand>(brand));
};

export const ThreadId = makeEntityId("ThreadId");

export type ThreadId = typeof ThreadId.Type;

export const ProjectId = makeEntityId("ProjectId");

export type ProjectId = typeof ProjectId.Type;

export const RunId = makeEntityId("RunId");

export type RunId = typeof RunId.Type;

export const GuestShareId = makeEntityId("GuestShareId");

export type GuestShareId = typeof GuestShareId.Type;

export const GuestMessageId = makeEntityId("GuestMessageId");

export type GuestMessageId = typeof GuestMessageId.Type;

export const RuntimeRequestId = makeEntityId("RuntimeRequestId");

export type RuntimeRequestId = typeof RuntimeRequestId.Type;
