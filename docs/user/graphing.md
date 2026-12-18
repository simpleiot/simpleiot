# Graphing Data

Simple IoT is designed to work with several other applications for storing time
series data and viewing this data in graphs.

## Victoria Metrics

[Victoria Metrics](https://victoriametrics.com/) is the recommended way to store
historical data. This database is efficient and can run on embedded platforms
like the Raspberry PI as well as desktop and server machines. To connect SIOT to
Victoria Metrics, add a [database node](database.md) and fill in the parameters.

Each point arrives in Victoria Metrics as the metric `points_value`, with the
point `type` and `key` and the node tags as labels. See the
[database page](database.md#victoria-metrics) for details.

## Grafana

[Grafana](https://grafana.com/) is a very powerful graphing solution that works
well with Victoria Metrics. Add a Prometheus or Victoria Metrics data source
pointing at the Victoria Metrics server, and query with
[MetricsQL](https://docs.victoriametrics.com/victoriametrics/metricsql/).

### Changing the Display name (labels) in Grafana

By default, Grafana names each trace with all of its labels:

![image-20240319110846431](assets/image-20240319110846431.png)

Often, much of this data is irrelevant or redundant with the query. One way to
change the label is with an Override:

<img src="assets/image-20240319111845396.png" alt="image-20240319111845396" style="zoom:50%;" />

This can be tedious to set up and maintain.

Often a better way is to
[add tags](https://docs.simpleiot.org/docs/user/database.html#adding-custom-tags)
to the nodes generating the data and then display the node tags in the trace
name. Select the signal generator values:

```
points_value{node.type="signalGenerator", type="value"}
```

and set the query's **Legend** to:

```
{{node.tag.machine}}:{{node.description}}
```

In this case we are displaying the node machine tag and description. The result
is very nice:

![image-20240319112206573](assets/image-20240319112206573.png)
