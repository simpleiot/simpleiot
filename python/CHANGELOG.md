# Changelog

All notable changes to the `simpleiot` Python package are documented here. The
format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/).

## [Unreleased]

- **A point can hold a time.** A `datetime` value is sent as a time point, and a
  received one reads as a `datetime`, to the microsecond. Needs a server with
  the same change.
- **Points can hold more than 64 KB.** A point's text or data can be up to 1 MB,
  and `encode_points` raises `ValueError` when the points encode to more than
  that. Needs a server with the same change.

## [0.1.0]

- **First release.** Connect with the shared token, read and write nodes and
  points, create, move, and delete nodes, and subscribe to point changes.
- **Set up nodes from a YAML file with `provision()`.** It uploads the file for
  the server to apply, as `siot import` does, and waits until it has, raising
  the server's error if it fails.
- **Autonomous rover example.** A simulated rover reports its position, speed,
  and battery to a dashboard with a live map and takes commands from it. It sets
  up its own nodes with `provision()`. See `examples/rover`.
