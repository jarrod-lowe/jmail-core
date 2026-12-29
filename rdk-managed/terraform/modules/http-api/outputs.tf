# Neither waits for the calls or the stage: a function that answers this API's calls may also
# make some, and would otherwise wait for itself.

output "execution_arn" {
  value       = aws_apigatewayv2_api.this.execution_arn
  description = "How the ARN of each call starts, for a policy that allows execute-api:Invoke."
}

output "url" {
  value       = aws_apigatewayv2_api.this.api_endpoint
  description = "The API's address, with no slash at the end."
}
