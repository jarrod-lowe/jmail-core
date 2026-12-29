output "tests" {
  # The policy first, so that a role which is there can also be used.
  depends_on = [aws_iam_role_policy.connections]
  value = {
    role_arn = aws_iam_role.this.arn
    values   = var.values
  }
  description = "What the pipeline needs to run the tests: their role, and the environment variables that they get."
}
