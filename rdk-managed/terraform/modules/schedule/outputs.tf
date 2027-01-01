locals {
  shown = {
    namespace  = "AWS/Scheduler"
    dimensions = { ScheduleGroup = aws_scheduler_schedule_group.this.name }
    region     = aws_scheduler_schedule_group.this.region
  }
}

# What belongs on the project's dashboard (DD-62): the alarm, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = [aws_cloudwatch_metric_alarm.errors.arn]
    lines = {
      schedule_starts   = [merge(local.shown, { metric = "InvocationAttemptCount" })]
      schedule_failures = [merge(local.shown, { metric = "TargetErrorCount" })]
    }
  }
  description = "What the project's dashboard shows of this schedule: the ARN of the alarm, and lines for graphs."
}
