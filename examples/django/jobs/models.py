from django.db import models


class Job(models.Model):
    """A text whose words are counted by the worker."""

    text = models.TextField()
    words = models.PositiveIntegerField(null=True)  # empty until the job is done
    created = models.DateTimeField(auto_now_add=True)

    class Meta:
        ordering = ["-created"]
