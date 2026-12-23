from unittest.mock import patch

from django.test import TestCase, override_settings

from .models import Job
from .tasks import count_words


@override_settings(CACHES={"default": {"BACKEND": "django.core.cache.backends.locmem.LocMemCache"}})
class JobTests(TestCase):
    def test_submitting_queues_a_job(self):
        with patch.object(count_words, "delay_on_commit") as queue:
            response = self.client.post("/", {"text": "one two three"})
        self.assertRedirects(response, "/")
        queue.assert_called_once_with(Job.objects.get().pk)

    def test_worker_stores_the_result(self):
        job = Job.objects.create(text="one two  three")
        with patch("jobs.tasks.time.sleep"):
            count_words(job.pk)
        self.assertContains(self.client.get("/"), "3 words counted in total")

    def test_empty_text_is_rejected(self):
        self.assertContains(self.client.post("/", {"text": ""}), "required")
        self.assertFalse(Job.objects.exists())
