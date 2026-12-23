import time

from celery import shared_task
from django.core.cache import cache

from .models import Job


@shared_task
def count_words(job_id):
    job = Job.objects.get(pk=job_id)
    time.sleep(2)  # stands in for slow work
    job.words = len(job.text.split())
    job.save(update_fields=["words"])
    cache.delete("total_words")  # the web process reads it from the same cache
