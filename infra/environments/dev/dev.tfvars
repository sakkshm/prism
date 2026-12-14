project  = "prism"
env      = "dev"
region   = "ap-south-1"
owner    = "sakkshm"
vpc_cidr = "10.42.0.0/16"
az_count = 2

# CodeDeploy is blocked in this AWS account (SubscriptionRequiredException),
# so the API uses the ECS rolling controller and deploy.sh calls update-service.
enable_codedeploy = false

# Keep one worker warm for demo responsiveness (no scale-from-zero delay).
worker_desired   = 1
worker_min       = 1
api_image_tag    = "cdeff79"
worker_image_tag = "cdeff79"
