from django import forms
from django.core.cache import cache
from django.db.models import Sum
from django.shortcuts import redirect, render

from .models import Job
from .tasks import count_words


class JobForm(forms.ModelForm):
    class Meta:
        model = Job
        fields = ["text"]
        widgets = {"text": forms.Textarea(attrs={"rows": 4})}


def total_words():
    return Job.objects.aggregate(total=Sum("words"))["total"] or 0


def index(request):
    form = JobForm(request.POST or None)
    if form.is_valid():
        job = form.save()
        count_words.delay_on_commit(job.pk)
        return redirect("index")
    jobs = list(Job.objects.all()[:20])
    return render(
        request,
        "jobs/index.html",
        {
            "form": form,
            "jobs": jobs,
            "waiting": any(job.words is None for job in jobs),
            "total": cache.get_or_set("total_words", total_words),
        },
    )
