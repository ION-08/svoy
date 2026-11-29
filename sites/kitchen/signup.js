// Subscription form: posts name + email to this site's own server.
(function(){
  var f=document.getElementById('sub');if(!f)return;
  var m=f.querySelector('.sub-msg');
  f.addEventListener('submit',function(e){e.preventDefault();
    var name=f.name.value.trim(),email=f.email.value.trim();
    if(!name){m.textContent='Введите имя';return}
    if(!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)){m.textContent='Проверьте email';return}
    if(!f.ok.checked){m.textContent='Нужно согласие с политикой';return}
    f.querySelector('button').disabled=true;
    fetch('/api/signup',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({name:name,email:email})})
      .then(function(r){if(r.status===429)throw 'rate';if(!r.ok)throw 'bad';m.textContent='Спасибо, '+name+'! Вы подписаны.';f.reset()})
      .catch(function(x){m.textContent=x==='rate'?'Слишком много попыток, попробуйте позже':'Не получилось, попробуйте ещё раз'})
      .finally(function(){f.querySelector('button').disabled=false});
  });
})();
