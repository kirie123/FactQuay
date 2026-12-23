const { chromium } = require('../.local/node_modules/playwright')
async function run(){
 const browser=await chromium.launch({executablePath:process.env.FQ_BROWSER,headless:true})
 try{
 const page=await browser.newPage()
 page.setDefaultTimeout(6000)
 const issues=[]
 page.on('pageerror',e=>issues.push(e.message))
 page.on('console',msg=>{if(msg.type()==='error' && !msg.text().includes('404'))issues.push(msg.text())})
 await page.goto(process.env.FQ_URL)
 await page.locator('#token').fill(process.env.FQ_TOKEN)
 await page.getByText('进入',{exact:true}).click()
 await page.getByText('待我审',{exact:true}).first().click()
 await page.locator('.row').first().click()
 page.once('dialog',d=>d.accept())
 await page.getByText('批准',{exact:true}).click()
 await page.getByText('暂无待处理记录').waitFor()
 await page.getByText('退出',{exact:true}).click()
 await page.locator('#token').waitFor()
 if(issues.length)throw Error(issues.join('\n'))
 }finally{await browser.close()}
}
run().catch(e=>{console.error(e);process.exitCode=1})
