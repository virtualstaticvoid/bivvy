"""Settings for development. Do not deploy them as they are."""

from pathlib import Path

BASE_DIR = Path(__file__).resolve().parent.parent

DEBUG = True
SECRET_KEY = "for-development-only"
ALLOWED_HOSTS = ["127.0.11.1", "django.local", "localhost"]  # see bivvy.yaml

INSTALLED_APPS = [
    "django.contrib.contenttypes",
    "django.contrib.staticfiles",
    "jobs",
]
MIDDLEWARE = [
    "django.middleware.security.SecurityMiddleware",
    "django.middleware.common.CommonMiddleware",
    "django.middleware.csrf.CsrfViewMiddleware",
    "django.middleware.clickjacking.XFrameOptionsMiddleware",
]
ROOT_URLCONF = "config.urls"
TEMPLATES = [
    {
        "BACKEND": "django.template.backends.django.DjangoTemplates",
        "APP_DIRS": True,
        "OPTIONS": {"context_processors": ["django.template.context_processors.request"]},
    }
]
STATIC_URL = "static/"
TIME_ZONE = "UTC"
USE_TZ = True

# With no host or user, this is the local socket and the system user's own role.
DATABASES = {"default": {"ENGINE": "django.db.backends.postgresql", "NAME": "app"}}

# Redis holds the queue in database 0 and the cache in database 1.
CELERY_BROKER_URL = "redis://localhost:6379/0"
CELERY_TASK_IGNORE_RESULT = True  # results are stored in PostgreSQL
CACHES = {
    "default": {
        "BACKEND": "django.core.cache.backends.redis.RedisCache",
        "LOCATION": "redis://localhost:6379/1",
    }
}
