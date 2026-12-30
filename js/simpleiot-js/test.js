// Codec tests against the fixtures data/point_fixture_test.go writes, so
// the JavaScript and Go encoders are checked against the same bytes.
// Run with `npm test` (node --test).

import assert from "node:assert/strict"
import { readFile } from "node:fs/promises"
import { test } from "node:test"
import {
	DataType,
	decodeNodes,
	decodePoints,
	encodePoints,
	maxMessageSize,
} from "./codec.js"
import { inboxPrefix, userIdFromToken } from "./siot-nats.js"

const fixture = (name) =>
	readFile(new URL(`./testdata/${name}`, import.meta.url))
const fixtureJSON = async (name) => JSON.parse(await fixture(name))

test("decodes points the way Go reads them", async () => {
	const bytes = new Uint8Array(await fixture("points.bin"))
	assert.deepEqual(decodePoints(bytes), await fixtureJSON("points.json"))
})

test("encodes points to the bytes Go wrote", async () => {
	const want = new Uint8Array(await fixture("points.bin"))
	const got = encodePoints(await fixtureJSON("points.json"))
	assert.deepEqual(got, want)
})

test("round-trips points", async () => {
	const points = await fixtureJSON("points.json")
	assert.deepEqual(decodePoints(encodePoints(points)), points)
})

test("round-trips signed ints at every width", () => {
	const values = [
		0,
		1,
		-1,
		127,
		-128,
		128,
		-129,
		32767,
		-32768,
		40000,
		-40000,
		2 ** 31,
		-(2 ** 31) - 1,
	]
	for (const value of values) {
		const [p] = decodePoints(
			encodePoints([{ type: "count", key: "0", dataType: 2, value }])
		)
		assert.equal(p.value, value)
	}
})

test("reads an empty key as 0, the way the store keeps it", () => {
	const [p] = decodePoints(
		encodePoints([{ type: "tombstone", key: "", value: 1 }])
	)
	assert.equal(p.key, "0")
})

test("fills in a missing time", () => {
	const before = Date.now()
	const [p] = decodePoints(
		encodePoints([{ type: "value", key: "0", value: 1 }])
	)
	const t = new Date(p.time).valueOf()
	assert.ok(t >= before - 1 && t <= Date.now() + 1, `time ${p.time} is not now`)
})

test("decodes a node reply", async () => {
	const bytes = new Uint8Array(await fixture("nodes.bin"))
	assert.deepEqual(decodeNodes(bytes), await fixtureJSON("nodes.json"))
})

test("throws the error in a node reply", async () => {
	const bytes = new Uint8Array(await fixture("nodes-error.bin"))
	assert.throws(() => decodeNodes(bytes), { message: "not in scope" })
	assert.deepEqual(decodeNodes(new Uint8Array(0)), [])
})

test("reads the user ID from a token", () => {
	const payload = btoa(JSON.stringify({ jti: "user-1", exp: 1 }))
	assert.equal(userIdFromToken(`eyJhbGciOiJIUzI1NiJ9.${payload}.sig`), "user-1")
	assert.equal(userIdFromToken("garbage"), "")
	assert.equal(inboxPrefix("user-1"), "_INBOX_user-1")
})

test("round-trips a field longer than 64 KB", () => {
	const text = "a".repeat(70000)
	const points = [
		{ type: "svg", key: "0", time: "2026-09-01T12:30:45.000Z", text },
	]
	const got = encodePoints(points)
	// count, type, key, time, and data type come before the data length
	assert.deepEqual(
		[...got.subarray(21, 27)],
		[0xff, 0xff, 0x70, 0x11, 0x01, 0x00]
	)
	assert.equal(decodePoints(got)[0].text, text)
})

test("refuses points larger than the message limit", () => {
	const text = "a".repeat(maxMessageSize)
	assert.throws(
		() => encodePoints([{ type: "svg", key: "0", text }]),
		/message limit/
	)
})

test("a time value keeps its nanoseconds", () => {
	for (const text of [
		"2026-12-30T08:00:35.123456789Z",
		"2026-12-30T08:00:35Z",
		"1969-12-31T23:59:59.5Z",
	]) {
		const [p] = decodePoints(
			encodePoints([{ type: "since", key: "0", dataType: DataType.Time, text }])
		)
		assert.equal(p.dataType, DataType.Time)
		assert.equal(p.text, text)
		assert.equal(p.value, 0)
	}
	// a zone offset is read, and written back in UTC
	const [p] = decodePoints(
		encodePoints([
			{
				type: "since",
				dataType: DataType.Time,
				text: "2026-12-30T03:00:35.1-05:00",
			},
		])
	)
	assert.equal(p.text, "2026-12-30T08:00:35.1Z")
	assert.throws(
		() =>
			encodePoints([{ type: "since", dataType: DataType.Time, text: "noon" }]),
		/invalid time value/
	)
})
