<a href="https://simpleiot.org"><img src="docs/images/siot-logo.png?raw=true" width="250" alt="Simple IoT logo"></a>

[![Go Reference](https://pkg.go.dev/badge/github.com/simpleiot/simpleiot.svg)](https://pkg.go.dev/github.com/simpleiot/simpleiot)
[![Scc Count Badge](https://sloc.xyz/github/simpleiot/simpleiot/?category=code)](https://github.com/simpleiot/simpleiot/)

**Enabling rich real-time interaction with remote devices.**

_The simple way to build connected, complex edge systems._

**Simple IoT** provides:

- A single application with no dependencies that can be run in both cloud and
  edge instances
- Painless synchronization of data in both directions. Write points, watch nodes
  you are interested in, and SIOT does the rest
- Local queuing of data at the edge while a device is offline, and automatic
  delivery of that backlog when the connection returns
- A flexible UI to view configuration.
- Beautiful dashboards that are easy to create with AI generated custom SVG
  widgets.
- A rules engine that runs on any instance (cloud or edge) that can trigger
  trigger on any data (config or telemetery).
- Support for Modbus, 1-wire, Shelly IoT, Linux GPIO, MQTT, Linux IIO, GPS CAN,
  and many other IO standards to come.
- Integration with other services like Victoria Metrics and Twilio
- A system that is easy to extend in
  [any language](https://docs.simpleiot.org/python/index.html) using NATS.

See [vision](docs/ref/vision.md), [architecture](docs/ref/architecture.md), and
[integration](docs/ref/integration.md) for addition discussion on these points.

See [detailed documentation](https://docs.simpleiot.org) for installation,
usage, and development information.

## Motivation

This project was developed while building real-world Industrial IoT applications
and has been driven by the following requirements:

- Data (state or configuration) can be changed anywhere — at edge devices or in
  the cloud and this data needs to be synchronized seamlessly between instances.
  Sensors, users, rules, etc. can all change data. Some edge systems have a
  local display where users can modify the configuration locally as well as in
  the cloud. Rules can also run in the cloud or on edge devices and modify data.
- Data bandwidth is limited in some IoT systems — especially those connected
  with Cat-M modems (< 100Kb/sec). Additionally, connectivity is not always
  reliable, and systems need to continue operating if not connected.
- Data collected while a device is offline still needs to reach the cloud. Every
  instance writes to a local store first, so sensor readings, configuration
  changes, and history are queued while the link is down and delivered in order
  once it comes back.

## Core ideas

The process of developing Simple IoT has been a path of reducing what started as
a fairly complex IoT system to simpler ideas. This is what we discovered along
the way:

1. Treat configuration and state data the same for purposes of storage and
   synchronization.
2. Represent this data using simple types
   ([Nodes and Points](https://docs.simpleiot.org/docs/ref/data.html)).
3. Organize this data in a graph.
4. All data flows through a message bus.
5. Run the same application in the cloud and at the edge.
6. Automatically sync common data between instances.

> [Design is the beauty of turning constraints into advantages.](https://www.webstock.org.nz/talks/design-is-the-beauty-of-turning-constraints-into-advantages/)
>
> - Ava Raskin

These constraints have resulted in Simple IoT becoming a flexible distributed
graph database optimized for IoT datasets. We'll explore these ideas more in the
[documentation](https://docs.simpleiot.org).

## Support, Community, Contributing, etc.

Pull requests are welcome - see [development](docs/ref/development.md) for more
thoughts on architecture, tooling, etc. Issues are labeled with "help wanted"
and "good first issue" if you would like to contribute to this project.

For support or to discuss this project, use one of the following options:

- [Documentation](https://docs.simpleiot.org)
- [Simple IoT community forum](https://community.tmpdir.org/c/simple-iot/5)
- open a GitHub issue
- [Simple IoT YouTube channel](https://www.youtube.com/@simple-iot)
- Subscribe to our [email newsletter](https://bec-systems.com/newsletter/) for
  project updates.

If you use this project, please let us know! It is really helpful to hear from
users.

## License

Apache Version 2.0

## Contributors

Thanks to contributors:

<a href="https://github.com/simpleiot/simpleiot/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=simpleiot/simpleiot" />
</a>

Made with [contrib.rocks](https://contrib.rocks).
