output "spike_bucket" {
  value = aws_s3_bucket.spike.id
}

output "vector_bucket" {
  value = aws_s3vectors_vector_bucket.spike.vector_bucket_name
}

output "codebuild_project" {
  value = aws_codebuild_project.spike.name
}

output "state_machine" {
  value = aws_sfn_state_machine.spike.arn
}
